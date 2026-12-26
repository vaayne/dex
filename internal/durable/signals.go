package durable

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

type SignalResult string

const (
	SignalDelivered SignalResult = "delivered"
	SignalDuplicate SignalResult = "duplicate"
	SignalInvalid   SignalResult = "invalid"
	SignalClosed    SignalResult = "closed"
	SignalNotFound  SignalResult = "not_found"
)

type Signal struct {
	name     string
	version  int
	validate func(JSONValue) error
}

func DefineSignal(name string, version int, validate func(JSONValue) error) *Signal {
	if name == "" || strings.Contains(name, "/") {
		panic(fmt.Sprintf("signal name %q must be non-empty without '/'", name))
	}
	if version < 1 {
		panic(fmt.Sprintf("signal %q version must be a positive integer", name))
	}
	return &Signal{name: name, version: version, validate: validate}
}

func (s *Signal) Kind() string { return s.name }
func (s *Signal) Version() int { return s.version }
func (s *Signal) Validate(value JSONValue) error {
	if s.validate == nil {
		return nil
	}
	return s.validate(value)
}
func (s *Signal) Key(key string) SignalKey {
	if key == "" {
		panic(fmt.Sprintf("signal %q key must be non-empty", s.name))
	}
	return SignalKey{Signal: s.name, Key: key}
}

func SignalMemoName(signal, key string) string {
	return "pi.signal." + signal + "/" + key
}

func signalVersion(source AnySignalSource) int {
	if versioned, ok := source.(interface{ Version() int }); ok && versioned.Version() > 0 {
		return versioned.Version()
	}
	return 1
}

func DeliverSignal(record *RawTask, source AnySignalSource, key string, value JSONValue, now float64) (SignalResult, *RawTask) {
	if record == nil {
		return SignalNotFound, nil
	}
	if record.State.Status == TaskTerminal || record.State.Status == TaskCompleting || record.AbortRequested {
		return SignalClosed, nil
	}
	if source == nil || key == "" {
		return SignalInvalid, nil
	}
	canonical, err := ToJSONValue(value)
	if err != nil {
		return SignalInvalid, nil
	}
	if err := source.Validate(canonical); err != nil {
		return SignalInvalid, nil
	}
	name := SignalMemoName(source.Kind(), key)
	if stored, ok := signalMemo(record.Memos, name); ok {
		if expired, _ := stored["expired"].(bool); expired {
			return SignalClosed, nil
		}
		return SignalDuplicate, nil
	}
	if record.State.Status == TaskSleeping && record.State.Until != nil && *record.State.Until <= now &&
		slices.Contains(record.State.Signals, SignalKey{Signal: source.Kind(), Key: key}) {
		updated := cloneTaskWithMemos(*record, JSONObject{name: JSONObject{"expired": true}})
		return SignalClosed, &updated
	}
	memo := JSONObject{"version": signalVersion(source), "value": canonical}
	updated := cloneTaskWithMemos(*record, JSONObject{name: memo})
	return SignalDelivered, &updated
}

func ReadSignal(memos JSONObject, source AnySignalSource, key string) (*ErasedSignalState, error) {
	if source == nil || key == "" {
		return nil, nil
	}
	stored, ok := signalMemo(memos, SignalMemoName(source.Kind(), key))
	if !ok {
		return nil, nil
	}
	if expired, _ := stored["expired"].(bool); expired {
		return &ErasedSignalState{Expired: true}, nil
	}
	return &ErasedSignalState{Value: stored["value"]}, nil
}

func CheckSleep(state TaskState[JSONValue, JSONValue], memos JSONObject, taskID TaskID) error {
	if state.Until == nil && len(state.Signals) == 0 {
		return fmt.Errorf("Task %d cannot sleep without until or signals", taskID)
	}
	for _, sig := range state.Signals {
		if sig.Signal == "" || sig.Key == "" {
			return fmt.Errorf("Task %d cannot sleep on an empty signal key", taskID)
		}
		stored, ok := signalMemo(memos, SignalMemoName(sig.Signal, sig.Key))
		if !ok {
			continue
		}
		if expired, _ := stored["expired"].(bool); expired {
			return fmt.Errorf("Task %d cannot sleep on signal %s key %s: it expired", taskID, sig.Signal, sig.Key)
		}
		if consumed, _ := stored["consumed"].(bool); consumed {
			return fmt.Errorf("Task %d cannot sleep on signal %s key %s: it already woke a wait", taskID, sig.Signal, sig.Key)
		}
	}
	return nil
}

func SleepDue(state TaskState[JSONValue, JSONValue], memos JSONObject, now float64) bool {
	return readySignalKey(state, memos) != nil || (state.Until != nil && *state.Until <= now)
}

func SleepWake(state TaskState[JSONValue, JSONValue], memos JSONObject, now float64) (*WakeReason, JSONObject, bool) {
	if ready := readySignalKey(state, memos); ready != nil {
		name := SignalMemoName(ready.Signal, ready.Key)
		stored, _ := signalMemo(memos, name)
		consumed := maps.Clone(stored)
		consumed["consumed"] = true
		return &WakeReason{Reason: WakeSignal, Signal: ready.Signal, Key: ready.Key}, JSONObject{name: consumed}, true
	}
	if state.Until == nil || *state.Until > now {
		return nil, nil, false
	}
	if len(state.Signals) == 0 {
		return &WakeReason{Reason: WakeTime}, nil, true
	}
	expired := make(JSONObject)
	for _, sig := range state.Signals {
		name := SignalMemoName(sig.Signal, sig.Key)
		if _, ok := signalMemo(memos, name); !ok {
			expired[name] = JSONObject{"expired": true}
		}
	}
	return &WakeReason{Reason: WakeExpired}, expired, true
}

func readySignalKey(state TaskState[JSONValue, JSONValue], memos JSONObject) *SignalKey {
	for i := range state.Signals {
		sig := state.Signals[i]
		stored, ok := signalMemo(memos, SignalMemoName(sig.Signal, sig.Key))
		if !ok {
			continue
		}
		if expired, _ := stored["expired"].(bool); expired {
			continue
		}
		if consumed, _ := stored["consumed"].(bool); consumed {
			continue
		}
		return &sig
	}
	return nil
}

func signalMemo(memos JSONObject, name string) (JSONObject, bool) {
	if memos == nil {
		return nil, false
	}
	raw, ok := memos[name]
	if !ok {
		return nil, false
	}
	stored, ok := raw.(JSONObject)
	return stored, ok
}

func cloneTaskWithMemos(record RawTask, updates JSONObject) RawTask {
	memos := make(JSONObject, len(record.Memos)+len(updates))
	maps.Copy(memos, record.Memos)
	maps.Copy(memos, updates)
	record.Memos = memos
	return record
}
