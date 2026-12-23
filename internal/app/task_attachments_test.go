package app_test

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
	tasktools "github.com/vaayne/dex/internal/task/tools"
)

type timelineEntryWithFiles struct {
	ID              int64        `json:"id"`
	Content         string       `json:"content"`
	AttachmentBotID string       `json:"attachmentBotId"`
	Attachments     []attachment `json:"attachments"`
}

func TestUserPostsFilesOnTaskTimeline(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.setModel(t, "tool")
	image := d.mustUpload(t, "screen.png", pngImage(t))
	file := d.mustUpload(t, "notes.txt", []byte("read these notes"))
	var other struct {
		ID string `json:"id"`
	}
	d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": "Other"}, &other, http.StatusCreated)

	var task, otherTask api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Files", "assigneeBotId": "default"}, &task, http.StatusCreated)
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{"title": "Other files", "assigneeBotId": other.ID}, &otherTask, http.StatusCreated)
	path := "/api/tasks/" + task.Key
	for _, ids := range [][]string{{"unavailable"}, {"../../control.sqlite"}, {file.ID, file.ID}, {}} {
		d.must(t, http.MethodPost, path+"/entries", map[string]any{"attachments": ids}, nil, http.StatusBadRequest)
	}
	d.must(t, http.MethodPost, "/api/tasks/"+otherTask.Key+"/entries", map[string]any{
		"content": "foreign upload", "attachments": []string{image.ID},
	}, nil, http.StatusBadRequest)

	status, raw := d.uploadForBot(t, other.ID, "file", "other.txt", []byte("other Bot file"))
	var otherFile attachment
	if err := json.Unmarshal([]byte(raw), &otherFile); err != nil || status != http.StatusCreated {
		t.Fatalf("other Bot upload = %d %s, %v", status, raw, err)
	}
	var posted timelineEntryWithFiles
	d.must(t, http.MethodPost, "/api/tasks/"+otherTask.Key+"/entries", map[string]any{
		"attachments": []string{otherFile.ID},
	}, &posted, http.StatusCreated)
	if posted.AttachmentBotID != other.ID || !slices.Equal(posted.Attachments, []attachment{otherFile}) {
		t.Fatalf("other Bot entry = %+v", posted)
	}
	status, header, body := d.getUploadForBot(t, posted.AttachmentBotID, otherFile.ID)
	if status != http.StatusOK || header.Get("Content-Disposition") != "attachment; filename=other.txt" || string(body) != "other Bot file" {
		t.Fatalf("download from owning Bot = %d, %v, %q", status, header, body)
	}

	var mixed, only timelineEntryWithFiles
	d.must(t, http.MethodPost, path+"/entries", map[string]any{
		"content": "See these files", "attachments": []string{image.ID, file.ID},
	}, &mixed, http.StatusCreated)
	if mixed.Content != "See these files" || mixed.AttachmentBotID != "default" || !slices.Equal(mixed.Attachments, []attachment{image, file}) {
		t.Fatalf("mixed entry = %+v", mixed)
	}
	d.must(t, http.MethodPost, path+"/entries", map[string]any{"attachments": []string{file.ID}}, &only, http.StatusCreated)
	if only.Content != "" || only.AttachmentBotID != "default" || !slices.Equal(only.Attachments, []attachment{file}) {
		t.Fatalf("attachment-only entry = %+v", only)
	}

	var detail struct {
		Entries []timelineEntryWithFiles `json:"entries"`
	}
	d.must(t, http.MethodGet, path, nil, &detail)
	for _, want := range []timelineEntryWithFiles{mixed, only} {
		i := slices.IndexFunc(detail.Entries, func(e timelineEntryWithFiles) bool { return e.ID == want.ID })
		if i < 0 || !slices.Equal(detail.Entries[i].Attachments, want.Attachments) || detail.Entries[i].AttachmentBotID != want.AttachmentBotID {
			t.Fatalf("entry %d missing files in timeline: %+v", want.ID, detail)
		}
	}
	var read struct {
		Entries []timelineEntryWithFiles `json:"entries"`
	}
	taskToolJSON(t, d, d.mainSession(t), "task_read", map[string]any{"id": task.Key, "afterSeq": 0}, &read)
	i := slices.IndexFunc(read.Entries, func(e timelineEntryWithFiles) bool { return e.ID == mixed.ID })
	if i < 0 || read.Entries[i].AttachmentBotID != "default" || !slices.Equal(read.Entries[i].Attachments, mixed.Attachments) {
		t.Fatalf("task_read omitted files: %+v", read)
	}
}

func TestUserSendsFilesToTaskDelivery(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	conn := controlWriteDB(t, dir)
	image := d.mustUpload(t, "feedback.png", pngImage(t))
	file := d.mustUpload(t, "feedback.txt", []byte("new feedback"))
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Review with files", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	sid := *task.ResponsibleSessionId
	waitQuiet(t, conn)

	d.setModel(t, "tool")
	run := newGatedRun(t, "timeline-files")
	d.send(t, sid, "bash "+taskJSON(t, map[string]string{"command": run.command}))
	run.waitStarted(t)
	path := "/api/tasks/" + task.Key
	d.must(t, http.MethodPost, path+"/entries", map[string]any{
		"content": "Inspect the files", "attachments": []string{image.ID, file.ID},
	}, nil, http.StatusCreated)
	w := d.watch(t, sid)
	w.until(t, "running Task receives the attachments on its steer", func(tr *transcript) bool {
		for _, item := range tr.items {
			if item.Kind == "task_wake" && item.Queued && item.Steer && slices.Equal(item.Attachments, []attachment{image, file}) {
				return true
			}
		}
		return false
	})
	run.open()
	waitQuiet(t, conn)

	var submitted tasktools.TaskInfo
	taskToolJSON(t, d, sid, "task_update", map[string]string{
		"id": task.Key, "status": "in_review", "result": "Initial draft",
	}, &submitted)
	if submitted.Status != "in_review" {
		t.Fatalf("delivery did not enter review: %+v", submitted)
	}
	waitQuiet(t, conn)
	d.must(t, http.MethodPatch, fmt.Sprintf("/api/bots/default/sessions/%d/settings", sid), map[string]string{
		"provider": "faux", "modelId": "echo",
	}, nil)
	d.must(t, http.MethodPost, path+"/entries", map[string]any{"attachments": []string{file.ID}}, nil, http.StatusCreated)
	var detail api.TaskDetail
	d.must(t, http.MethodGet, path, nil, &detail)
	if detail.Task.Status != api.TaskStatusInProgress || *detail.Task.ResponsibleSessionId != sid {
		t.Fatalf("attachment-only feedback did not resume the same delivery: %+v", detail.Task)
	}
	w.until(t, "model receives a readable file path on review feedback", answeredWith(file.Path))
}

func TestUserCannotSendOversizeTaskReviewFeedback(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "tool")
	file := d.mustUpload(t, "large.bin", make([]byte, 18<<20))
	var task api.TaskSummary
	d.must(t, http.MethodPost, "/api/tasks", map[string]string{
		"title": "Review", "assigneeBotId": "default", "status": "in_progress",
	}, &task, http.StatusCreated)
	conn := controlWriteDB(t, dir)
	waitQuiet(t, conn)
	var delivery tasktools.TaskInfo
	taskToolJSON(t, d, *task.ResponsibleSessionId, "task_update", map[string]string{
		"id": task.Key, "status": "in_review", "result": "Verified",
	}, &delivery)
	waitQuiet(t, conn)
	path := "/api/tasks/" + task.Key
	var before, after api.TaskDetail
	d.must(t, http.MethodGet, path, nil, &before)
	status, body := d.call(t, http.MethodPost, path+"/entries", map[string]any{"attachments": []string{file.ID}})
	if status != http.StatusBadRequest || !strings.Contains(body, "16 MiB") || !strings.Contains(body, file.Name) {
		t.Fatalf("oversize feedback must be refused with the file and limit: %d %s", status, body)
	}
	d.must(t, http.MethodGet, path, nil, &after)
	if before.Task.Status != "in_review" || after.Task.Status != before.Task.Status || after.Task.Revision != before.Task.Revision ||
		len(after.Entries) != len(before.Entries) {
		t.Fatalf("oversize feedback changed the Task: before=%+v after=%+v", before.Task, after.Task)
	}
}
