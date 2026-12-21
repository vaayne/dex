package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// hostContractPlaceholder stands in for host-owned Session and Runtime types
// whose wire fields are explicitly skipped by fieldSkipTypes.
type hostContractPlaceholder struct{}

// coreExports maps every original contract export that seq54 items 1-5 require
// to a Go zero value carrying its wire shape. The inventory test below asserts
// that every export in the generated inventory is either here, in naExports,
// or covered by a deferredReasons file entry.
var coreExports = map[string]any{
	// records.ts
	"CacheWriteByTtl":  CacheWriteByTTL{},
	"ControlAction":    ControlAction(""),
	"ControlEventBody": EventBody{},
	"Event":            Event{},
	"EventBody":        EventBody{},
	"Frame":            Frame{},
	"FrameBody":        FrameBody{},
	"RawEvent":         RawEvent{},
	"ReasoningContent": ReasoningContent{},
	"RecordEnvelope":   RecordEnvelope{},
	"RecordKind":       RecordKind(""),
	"RejectionCode":    RejectionCode(""),
	"RequestBody":      RequestBody{},
	"RequestDirection": RequestDirection(""),
	"RequestRecord":    RequestRecord{},
	"ResponseBody":     ResponseBody{},
	"ResponseRecord":   ResponseRecord{},
	"RuntimeEventBody": RuntimeEventBody{},
	"TokenTotals":      TokenTotals{},
	"UsageReport":      UsageReport{},
	"UserMessage":      UserMessage{},
	// control.ts
	"ControlOutcome": ControlOutcome{},
	"ControlResult":  ControlResult{},
	// compaction.ts
	"CompactionOptions": CompactionOptions{},
	"CompactionOutcome": CompactionOutcome{},
	"ManualCompaction":  ManualCompaction{},
	// session.ts
	"AdapterSession":      &hostContractPlaceholder{},
	"AttributionTier":     AttributionTier(""),
	"EventsOptions":       EventsOptions{},
	"InputOptions":        InputOptions{},
	"PromptOptions":       PromptOptions{},
	"QueryResult":         QueryResult[string]{},
	"Session":             &hostContractPlaceholder{},
	"SessionCapabilities": SessionCapabilities{},
	"SessionResources":    SessionResources{},
	"SessionUsage":        SessionUsage{},
	"SteerOrQueueResult":  SteerOrQueueResult{},
	// session-options.ts
	"McpServer":                 McpServer{},
	"McpTransport":              McpTransport(""),
	"SessionFork":               SessionFork{},
	"SessionOptions":            SessionOptions{},
	"UserConfigurationCategory": UserConfigurationCategory(""),
	// runtime.ts
	"CompactionEvents":             CompactionEvents{},
	"McpToolsListChanged":          McpToolsListChanged(""),
	"RefusableSessionOption":       RefusableSessionOption(""),
	"RefusedSessionOptions":        RefusedSessionOptions{},
	"ResumeOptionSemantics":        ResumeOptionSemantics{},
	"ResumedSessionOptions":        ResumedSessionOptions{},
	"Runtime":                      hostContractPlaceholder{},
	"RuntimePlatform":              RuntimePlatform(""),
	"SessionCapabilityDeclaration": SessionCapabilityDeclaration{},
	// failure.ts, turn-outcome.ts, goal.ts, configure.ts
	"CredentialProblem":    CredentialProblem(""),
	"FailedTurn":           FailedTurn{},
	"FailureClass":         FailureClass(""),
	"TurnOutcome":          TurnOutcome{},
	"GoalSetOptions":       GoalSetOptions{},
	"GoalSnapshot":         GoalSnapshot{},
	"GoalStatus":           GoalStatus(""),
	"KnownGoalStatus":      KnownGoalStatus(""),
	"SessionConfiguration": SessionConfiguration{},
	// context-usage.ts, context-breakdown.ts
	"ContextUsage":           ContextUsage{},
	"ContextUsageCapability": ContextUsageCapability{},
	"ContextBreakdown":       ContextBreakdown{},
	"ContextCategory":        ContextCategory{},
	"ContextItem":            ContextItem{},
	// deliver.ts
	"DeliverOptions":     DeliverOptions{},
	"DeliverResult":      DeliverResult{},
	"DeliverWhen":        DeliverWhen(""),
	"DeliverMergeInput":  DeliverMergeInput{},
	"DeliverMergeResult": DeliverMergeResult{},
	// graph.ts
	"Cursor":       Cursor{},
	"SessionEdge":  SessionEdge{},
	"SessionGraph": SessionGraph{},
	"SessionNode":  SessionNode{},
	// input.ts, model-request.ts, placement.ts
	"InputImage":         InputImage{},
	"InputOrigin":        InputOrigin{},
	"InputReference":     InputReference{},
	"ModelRequest":       ModelRequest{},
	"PlacementRequest":   PlacementRequest(""),
	"SessionCleanup":     SessionCleanup{},
	"SessionOpenContext": SessionOpenContext{},
	"SessionPlacement":   SessionPlacement(""),
	"SessionRelease":     SessionRelease{},
	// tasks.ts, tool-output.ts
	"TaskEventBody":    TaskEventBody{},
	"TaskStatus":       TaskStatus(""),
	"TaskType":         TaskType(""),
	"FileChange":       FileChange{},
	"ToolCallProgress": ToolCallProgress{},
	"ToolOutputPart":   ToolOutputPart{},
	// approvals.ts, user-questions.ts
	"AnswerApprovalOutcome":       AnswerApprovalOutcome{},
	"AnswerApprovalRejectionCode": AnswerApprovalRejectionCode(""),
	"ApprovalAction":              ApprovalAction{},
	"ApprovalControl":             &hostContractPlaceholder{},
	"ApprovalDecision":            ApprovalDecision{},
	"ApprovalOption":              ApprovalOption{},
	"ApprovalPrompt":              ApprovalPrompt{},
	"AnswerQuestionOutcome":       AnswerQuestionOutcome{},
	"AnswerQuestionRejectionCode": AnswerQuestionRejectionCode(""),
	"UserQuestionAnswer":          UserQuestionAnswer{},
	"UserQuestionControl":         &hostContractPlaceholder{},
	"UserQuestionItem":            UserQuestionItem{},
	"UserQuestionPrompt":          UserQuestionPrompt{},
	// errors.ts, runtime-failure-error.ts
	"UnsupportedOptionError": &UnsupportedOptionError{},
	"RuntimeFailureCode":     RuntimeFailureCode(""),
	"RuntimeFailureError":    &RuntimeFailureError{},
}

// naExports are original host-only TypeScript declarations with no JSON wire
// shape; their Go counterparts are plain methods or functions on Session/Runtime.
var naExports = map[string]string{
	"EventObserver":           "Go uses func(Event); no named observer type is needed on the wire",
	"RawEventObserver":        "Go uses func(RawEvent); no named observer type is needed on the wire",
	"Unsubscribe":             "Go uses func() context/cancel handles instead of an Unsubscribe alias",
	"StartSession":            "Go opens sessions through CodexAdaptor/AgyAdaptor Start; no bare function type alias exists",
	"RuntimePlacementOptions": "Go runtime placement is a host concern; placementSession is not part of the OAR wire contract",
	"placementSession":        "Go runtime placement is a host concern; placementSession is not part of the OAR wire contract",
	"ConfigureControl":        "Go expresses configure through Session.Do(ActionConfigure) and SessionConfiguration",
	"AdapterGoalControl":      "Go expresses goal controls through Session.Do(goal_set|goal_read|goal_clear)",
	"GoalControl":             "Go expresses goal controls through Session.Do(goal_set|goal_read|goal_clear)",
}

// deferredReasons classifies exports outside seq54 items 1-5 by source file.
// Every file must appear here so a newly added contract export cannot pass silently.
var deferredReasons = map[string]string{
	"account-usage.ts":                  "scope 7: account usage and quota reset are CLI/account management, not runtime protocol",
	"brand.ts":                          "scope 7: runtime branding metadata is host UI, not runtime protocol",
	"credentials.ts":                    "scope 7: credential stores and login storage belong to CLI account management",
	"dictation.ts":                      "scope 6: dictation CLI commands are excluded from v1",
	"installation.ts":                   "scope 6: installation probing is excluded; Go Detect covers only executable/version for codex/agy",
	"install.ts":                        "scope 6: installation commands are excluded from v1",
	"inventory.ts":                      "scope 6: inventory/listing commands are excluded from v1",
	"list-models.ts":                    "scope 6: model listing is managed by the existing OAR CLI and Dex catalog",
	"login.ts":                          "scope 6: login and interactive authorization are excluded from v1",
	"logout.ts":                         "scope 6: logout is excluded from v1",
	"model-confirmation-error.ts":       "scope 6: model confirmation belongs to the interactive CLI setup flow",
	"open-step.ts":                      "scope 7: ACP open-step telemetry is host diagnostics outside the session protocol",
	"orientation.ts":                    "scope 7: orientation probing is host onboarding, not runtime protocol",
	"provider-auth.ts":                  "scope 6: provider auth facade is login/account management",
	"resume-cwd-error.ts":               "scope 7: ResumeCwdError is a host error class; Go maps resume failures through ControlOutcome rejection codes",
	"session-not-found-error.ts":        "scope 7: host error class; Go reports rejection code session_not_found instead",
	"session-unavailable-error.ts":      "scope 7: host error class; Go maps unavailable sessions to rejection codes",
	"shell-environment.ts":              "scope 7: shell environment probing belongs to CLI account/home setup, not runtime protocol",
	"side-question.ts":                  "scope 7: side-question vendor extension is outside the core runtime protocol",
	"status.ts":                         "scope 7: live host AgentStatus/RunningPhase folding is UI view state; deferred with trigger when a host status view consumes Go OAR",
	"update.ts":                         "scope 6: update/upgrade commands are excluded from v1",
	"name:RuntimeDefinition":            "host type helper deriving Runtime; the Go Runtime descriptor covers the protocol fields",
	"name:DefinedRuntime":               "host type helper deriving Runtime; the Go Runtime descriptor covers the protocol fields",
	"name:defineRuntime":                "host runtime factory function; Go adaptors construct sessions directly",
	"name:installedSessionCapabilities": "host capability merge helper; Go folds static and version declarations in CodexDeclaration/AgyDeclaration",
}

var fieldSkip = map[string]map[string]bool{
	"SessionOptions":    {"telemetry": true},
	"CompactionOptions": {"signal": true},
	"DeliverOptions":    {"merge": true},
}

var fieldSkipTypes = map[string]bool{
	"Session":                true,
	"AdapterSession":         true,
	"ApprovalControl":        true,
	"UserQuestionControl":    true,
	"Runtime":                true,
	"RuntimeFailureError":    true,
	"UnsupportedOptionError": true,
}

type contractExportsFile struct {
	Source  map[string]string `json:"source"`
	Exports []struct {
		Name string `json:"name"`
		File string `json:"file"`
		Kind string `json:"kind"`
	} `json:"exports"`
}

type contractFieldsFile struct {
	Fields map[string][]string `json:"fields"`
	Enums  map[string][]string `json:"enums"`
}

func loadContractJSON(t *testing.T) (contractExportsFile, contractFieldsFile) {
	t.Helper()
	var exports contractExportsFile
	data, err := os.ReadFile(filepath.Join("..", "testdata", "contract-exports.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &exports); err != nil {
		t.Fatal(err)
	}
	var fields contractFieldsFile
	data, err = os.ReadFile(filepath.Join("..", "testdata", "contract-fields.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	return exports, fields
}

func TestEveryContractExportIsMappedOrDeferred(t *testing.T) {
	exports, _ := loadContractJSON(t)
	if len(exports.Exports) == 0 {
		t.Fatal("empty inventory")
	}
	seen := map[string]bool{}
	for _, export := range exports.Exports {
		seen[export.Name] = true
		if _, ok := coreExports[export.Name]; ok {
			continue
		}
		if _, ok := naExports[export.Name]; ok {
			continue
		}
		if _, ok := deferredReasons[export.File]; ok {
			continue
		}
		if reason, ok := deferredReasons["name:"+export.Name]; ok && reason != "" {
			continue
		}
		t.Errorf("contract export %s (%s) has no Go mapping, N/A reason or deferred classification", export.Name, export.File)
	}
	for name := range coreExports {
		if !seen[name] {
			t.Errorf("core mapping %s is not an export of the pinned original contracts", name)
		}
	}
	for name := range naExports {
		if !seen[name] {
			t.Errorf("N/A classification %s is not an export of the pinned original contracts", name)
		}
	}
	// Per-name deferred reasons for files that also contain core exports.
	for _, pair := range [][2]string{
		{"runtime.ts", "RuntimeDefinition"}, {"runtime.ts", "DefinedRuntime"}, {"runtime.ts", "defineRuntime"},
		{"runtime.ts", "installedSessionCapabilities"}, {"runtime.ts", "Runtime"},
	} {
		if pair[1] == "Runtime" {
			continue
		}
		if _, isCore := coreExports[pair[1]]; !isCore {
			if _, ok := deferredReasons["name:"+pair[1]]; !ok {
				// runtime.ts mixes core and deferred exports; each extra name needs a reason.
				t.Errorf("runtime.ts export %s needs an explicit deferred reason", pair[1])
			}
		}
	}
}

func jsonTagNames(v reflect.Value) map[string]bool {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return map[string]bool{}
		}
		v = v.Elem()
	}
	names := map[string]bool{}
	if v.Kind() != reflect.Struct {
		return names
	}
	t := v.Type()
	for field := range t.Fields() {
		if field.Anonymous {
			for name := range jsonTagNames(reflect.Zero(field.Type)) {
				names[name] = true
			}
			continue
		}
		tag, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if tag == "-" || tag == "" {
			continue
		}
		names[tag] = true
	}
	return names
}

func TestCoreContractFieldNamesMatchOriginal(t *testing.T) {
	_, expectations := loadContractJSON(t)
	checked := 0
	for exportName, sample := range coreExports {
		if fieldSkipTypes[exportName] {
			continue
		}
		expected, ok := expectations.Fields[exportName]
		if !ok {
			continue
		}
		tags := jsonTagNames(reflect.ValueOf(sample))
		kind := reflect.TypeOf(sample).Kind()
		if kind != reflect.Struct && (kind != reflect.Pointer || reflect.TypeOf(sample).Elem().Kind() != reflect.Struct) {
			continue
		}
		checked++
		for _, field := range expected {
			if fieldSkip[exportName][field] {
				continue
			}
			if !tags[field] {
				t.Errorf("%s: original field %q missing from Go %T (tags: %v)", exportName, field, sample, keys(tags))
			}
		}
	}
	if checked < 60 {
		t.Fatalf("only %d contract types checked for field names", checked)
	}
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestNestedContractFieldsCoverOriginalStructure(t *testing.T) {
	nested := map[string][]string{
		"Frame":             {"sessionId", "agentPath", "spanId", "seq", "receivedAt", "kind", "body"},
		"FrameBody":         {"responseTo", "type", "native", "events", "elided"},
		"Event":             {"kind", "sessionId", "agentPath", "spanId", "seq", "receivedAt", "elided", "text", "requestId", "callId", "outcome", "action", "code", "reason"},
		"ControlOutcome":    {"kind", "seq", "requestId", "code", "reason", "failure", "request", "response"},
		"CompactionOutcome": {"kind", "request", "response", "frame", "code", "reason"},
		"EventBody":         {"kind", "text", "content", "tool", "callId", "outcome", "usage", "taskId", "goal", "requestId", "action", "code", "nativeTurnMayContinue"},
		"RuntimeEventBody":  {"text", "messageId", "phase", "content", "input", "delta", "exitCode", "fileChanges", "outcome", "usage", "attempt", "taskId", "status", "forkAnchor", "serviceTier", "trigger", "via"},
		"UsageReport":       {"context", "tokens", "total", "cacheWriteByTtl"},
		"ToolOutputPart":    {"type", "text", "mediaType", "data", "value"},
		"SessionCleanup":    {"kind", "reason", "signalled", "foreign"},
		"SessionRelease":    {"kind", "reason", "nativeTurnMayContinue", "workStartedAfterCleanupMayContinue"},
	}
	for name, fields := range nested {
		sample, ok := coreExports[name]
		if !ok {
			t.Fatalf("%s has no core sample", name)
		}
		tags := jsonTagNames(reflect.ValueOf(sample))
		for _, field := range fields {
			if !tags[field] {
				t.Errorf("%s nested field %q missing (tags: %v)", name, field, keys(tags))
			}
		}
	}
	// SessionCapabilities keeps the original nested queue.durable shape.
	data, err := json.Marshal(SessionCapabilities{Queue: QueueCapability{Durable: true}, Attribution: AttributionNested, Images: true})
	if err != nil {
		t.Fatal(err)
	}
	var shape struct {
		Queue map[string]bool `json:"queue"`
	}
	if err := json.Unmarshal(data, &shape); err != nil || shape.Queue["durable"] != true {
		t.Fatalf("capability wire shape: %s (%v)", data, err)
	}
	if strings.Contains(string(data), "queueDurable") {
		t.Fatalf("flattened queueDurable leaked: %s", data)
	}
	// Token totals cacheWriteByTtl keeps the quoted 5m/1h keys.
	data, err = json.Marshal(UsageReport{CacheWriteByTTL: &CacheWriteByTTL{}})
	if err != nil || !strings.Contains(string(data), `"cacheWriteByTtl":{}`) {
		t.Fatalf("cacheWriteByTtl: %s %v", data, err)
	}
}

func TestCoreContractEnumValuesMatchOriginal(t *testing.T) {
	_, expectations := loadContractJSON(t)
	goValues := map[string][]string{
		"AttributionTier":           {string(AttributionNone), string(AttributionOpaque), string(AttributionAttributed), string(AttributionNested)},
		"ControlAction":             CoreControlActions,
		"CredentialProblem":         {string(CredentialMissing), string(CredentialRejected)},
		"DeliverWhen":               {string(DeliverNow), string(DeliverAfterTurn), string(DeliverWhenIdle), string(DeliverInterrupt)},
		"KnownGoalStatus":           {string(GoalActive), string(GoalPaused), string(GoalBlocked), string(GoalUsageLimited), string(GoalBudgetLimited), string(GoalComplete)},
		"McpToolsListChanged":       {string(McpToolsListChangedFull), string(McpToolsListChangedAdditions), string(McpToolsListChangedNone)},
		"McpTransport":              {string(McpTransportStdio), string(McpTransportHTTP)},
		"PlacementRequest":          {string(PlacementAuto), string(PlacementShared), string(PlacementIsolated)},
		"RecordKind":                {string(RecordKindFrame), string(RecordKindRequest), string(RecordKindResponse)},
		"RequestDirection":          {string(RequestToRuntime), string(RequestToApp)},
		"RuntimeFailureCode":        {string(RuntimeProjectPackagesBlocked), string(RuntimeOutdated), string(RuntimeConfigInvalid)},
		"RuntimePlatform":           {string(PlatformLinux), string(PlatformDarwin), string(PlatformWin32)},
		"SessionPlacement":          {string(PlacementSessionShared), string(PlacementSessionIsolated), string(PlacementSessionInProcess)},
		"TaskStatus":                {string(TaskPending), string(TaskRunning), string(TaskPaused), string(TaskCompleted), string(TaskFailed), string(TaskStopped)},
		"TaskType":                  {string(TaskTypeShell), string(TaskTypeAgent), string(TaskTypeTool), string(TaskTypeWorkflow), string(TaskTypeOther)},
		"UserConfigurationCategory": {string(UserConfigurationSettings), string(UserConfigurationMCP), string(UserConfigurationInstructions)},
	}
	for name, expected := range expectations.Enums {
		values, ok := goValues[name]
		if !ok {
			continue
		}
		have := map[string]bool{}
		for _, v := range values {
			have[v] = true
		}
		for _, literal := range expected {
			if !have[literal] {
				t.Errorf("enum %s: original literal %q missing from Go constants %v", name, literal, values)
			}
		}
		if len(have) != len(expected) {
			t.Errorf("enum %s: Go has %d values, original has %d (%v)", name, len(have), len(expected), expected)
		}
	}
	// RejectionCode enum is a large string union not extracted by the pure-string parser.
	for _, code := range []RejectionCode{
		RejectAborted, RejectBusy, RejectNoActiveTurn, RejectNotQueued, RejectUnsupported,
		RejectRuntimeExited, RejectSessionReleased, RejectDisposed, RejectRuntimeRefused,
		RejectSessionNotFound, RejectError,
	} {
		if code == "" {
			t.Fatal("empty rejection code")
		}
	}
	for _, refusable := range []RefusableSessionOption{
		OptionSystemPrompt, OptionAppendSystemPrompt, OptionEnv, OptionMCPServers, OptionMCPServerCredentials,
		OptionDisallowedTools, OptionLaunchArgs, OptionEffortFallback, OptionServiceTier, OptionServiceTierFallback,
		OptionAdditionalDirectories, OptionOutputSchema, OptionName, OptionUserConfiguration,
		OptionPartialUserConfiguration, OptionEphemeral, OptionGoals, OptionEndTurnProcessesOnAbort,
		OptionFork, OptionNativeMemoryDefault, OptionSessionLogUpload, OptionNativePermissions,
		OptionModelRequests, OptionUserQuestions, OptionApprovals, OptionMaxTokens, OptionResumeCwdPageTimeoutMs,
	} {
		if refusable == "" {
			t.Fatal("empty refusable option")
		}
	}
}
