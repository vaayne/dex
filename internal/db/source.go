package db

// Values of submissions.source. The source names who produced a Session input.
// The origin column is only the reply route, so a wake can inherit the Web or a
// channel route and still never carry user authority.
const (
	// SourceEvent is an Event Session batch.
	SourceEvent = "event"
	// SourceEventReport is a Main input with Event references.
	SourceEventReport = "event_report"
	// SourceUser is a direct human message from Web or a paired channel.
	SourceUser = "user"
	// SourceParent is a turn that the parent Session delegated to its child.
	SourceParent = "parent"
	// SourceChild is the result of a child Session for its parent.
	SourceChild = "child"
	// SourceAutomation is a scheduled Automation run.
	SourceAutomation = "automation"
	// SourceDream is a memory dream digest.
	SourceDream = "dream"
	// SourceWake is a Monitor or Process wake.
	SourceWake = "wake"
	// SourceTask is a Task wake for the responsible Session of the Task.
	SourceTask = "task"
	// SourceReset is a context reset handoff.
	SourceReset = "reset"
)
