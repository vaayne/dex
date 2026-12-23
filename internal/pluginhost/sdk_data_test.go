package pluginhost

import (
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserArchivesAnArticleInPluginStorage(t *testing.T) {
	// Given an installed plugin and its own VM context.
	dir := t.TempDir()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	s, err := New(t.Context(), conn, nil, nil, dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := sqlc.New(conn).SavePluginPackage(ctx, sqlc.SavePluginPackageParams{Name: "archive", Manifest: "{}", Digest: "fixture", Package: []byte("fixture")}); err != nil {
		t.Fatal(err)
	}
	// When a plugin writes markup, binary data and a JSON index.
	const script = `globalThis.dexPlugin = { async poll() {
 await dex.fs.mkdir("posts");
 await dex.fs.writeText("posts/a","正文");
 await dex.fs.writeBytes("posts/b","AP8=");
 await dex.kv.set("index",{path:"posts/a"},{ttlSeconds:60});
 const record = await dex.kv.get("index");
 const files = await dex.fs.list("posts");
 const keys = await dex.kv.list("ind");
 const text = await dex.fs.readText(record.path);
 const size = (await dex.fs.stat(record.path)).size;
 const bytes = await dex.fs.readBytes("posts/b");
 await dex.fs.remove("posts/b");
 await dex.kv.delete("index");
 return text === "正文" && size === 6 && bytes === "AP8=" && files.length === 2 &&
   keys.length === 1 && await dex.kv.get("index") === null;
 }};`
	raw, err := s.execute(callContext(ctx, "archive", nil, nil), []byte(script), callPoll, []byte("null"), pollTimeout)
	// Then the plugin can read the original data and remove the temporary index.
	if err != nil || string(raw) != "true" {
		t.Fatalf("storage result %s, %v", raw, err)
	}
}

func TestUserReinstallsWithoutPriorPluginData(t *testing.T) {
	// Given an installed plugin with an archived article and a key.
	h := newPollHost(t)
	ctx := t.Context()
	h.must(nil, h.StartSources(ctx))
	h.must(h.WriteSourceFile(ctx, "draft.ts", managedWebhook))
	h.must(nil, h.Data().WriteText(ctx, "draft", "article", "private"))
	h.must(nil, h.Data().SetKV(ctx, "draft", "index", []byte("true"), 0))

	// When the Owner deletes the plugin and installs another with the same name.
	h.must(h.DeletePlugin(ctx, api.DeletePluginRequestObject{Name: "draft"}))
	h.must(h.WriteSourceFile(ctx, "draft.ts", managedWebhook))

	// Then the new installation cannot read the previous installation's data.
	files, err := h.Data().ListFiles(ctx, "draft", ".")
	if err != nil || len(files) != 0 {
		t.Fatalf("reinstalled plugin inherited files: %v, %v", files, err)
	}
	keys, err := h.Data().ListKV(ctx, "draft", "")
	if err != nil || len(keys) != 0 {
		t.Fatalf("reinstalled plugin inherited keys: %v, %v", keys, err)
	}
}
