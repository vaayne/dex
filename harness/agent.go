package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/delta"
)

type Selection struct {
	Names  []string `json:"-"`
	Add    []string `json:"add,omitempty"`
	Remove []string `json:"remove,omitempty"`
}

func (s Selection) MarshalJSON() ([]byte, error) {
	if s.Names != nil {
		return json.Marshal(s.Names)
	}
	type edit Selection
	return json.Marshal(edit(s))
}

func (s *Selection) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '[' {
		return json.Unmarshal(data, &s.Names)
	}
	type edit Selection
	return json.Unmarshal(data, (*edit)(s))
}

type AgentState struct {
	Model         *durable.ModelRef           `json:"model,omitempty"`
	ThinkingLevel ai.ModelThinkingLevel       `json:"thinkingLevel,omitempty"`
	Extensions    *Selection                  `json:"extensions,omitempty"`
	Tools         *Selection                  `json:"tools,omitempty"`
	ModelTools    *Selection                  `json:"modelTools,omitempty"`
	Instructions  *string                     `json:"instructions,omitempty"`
	Cwd           *string                     `json:"cwd,omitempty"`
	MaxTurns      *int                        `json:"maxTurns,omitempty"`
	Compaction    *durable.CompactionSettings `json:"compaction,omitempty"`
}

var AgentDoc = durable.DefineDoc(durable.DocDefinition[AgentState]{
	Kind: "pi.agent", Version: 1,
	History: durable.HistoryRewindable, Fork: durable.ForkAsOf,
	Initial:        func() AgentState { return AgentState{} },
	CheckpointWhen: func(durable.JSONObject, []durable.Op, durable.CheckpointInfo) bool { return true },
})

type Change[T any] struct {
	set   bool
	value *T
}

func SetTo[T any](value T) Change[T] { return Change[T]{set: true, value: &value} }
func Cleared[T any]() Change[T]      { return Change[T]{set: true} }

type ExtensionEdit struct{ Add, Remove []*durable.Extension }
type ExtensionChange struct {
	List []*durable.Extension
	Edit *ExtensionEdit
}
type ToolEdit struct{ Add, Remove []*durable.ToolRegistration }
type ToolChange struct {
	List []*durable.ToolRegistration
	Edit *ToolEdit
}
type AgentChange struct {
	Model         Change[durable.ModelRef]
	ThinkingLevel Change[ai.ModelThinkingLevel]
	Extensions    Change[ExtensionChange]
	Tools         Change[ToolChange]
	ModelTools    Change[ToolChange]
	Instructions  Change[string]
	Cwd           Change[string]
	MaxTurns      Change[int]
	Compaction    Change[durable.CompactionSettings]
}

func Configure(tx durable.Tx, id durable.ConversationID, change AgentChange) error {
	doc, err := durable.TxDoc(tx, AgentDoc, id)
	if err != nil {
		return err
	}
	if change.MaxTurns.value != nil && *change.MaxTurns.value < 1 {
		return fmt.Errorf("maxTurns must be positive")
	}
	if change.Compaction.value != nil {
		if err := validateCompaction(*change.Compaction.value); err != nil {
			return err
		}
		for _, override := range change.Compaction.value.ModelOverrides {
			if err := validateCompaction(override); err != nil {
				return err
			}
		}
	}
	extensions := mapChange(change.Extensions, func(value ExtensionChange) Selection {
		if value.Edit != nil {
			return Selection{Add: extensionKeys(value.Edit.Add), Remove: extensionKeys(value.Edit.Remove)}
		}
		return Selection{Names: extensionKeys(value.List)}
	})
	return applyAgentChanges(doc,
		field("model", change.Model), field("thinkingLevel", change.ThinkingLevel),
		field("extensions", extensions), field("tools", mapChange(change.Tools, toolSelection)),
		field("modelTools", mapChange(change.ModelTools, toolSelection)), field("instructions", change.Instructions),
		field("cwd", change.Cwd), field("maxTurns", change.MaxTurns), field("compaction", change.Compaction))
}

func validateCompaction(settings durable.CompactionSettings) error {
	for _, count := range []*int{settings.ReserveTokens, settings.KeepRecentTokens, settings.BackgroundTokens} {
		if count != nil && *count < 0 {
			return fmt.Errorf("compaction token counts must be nonnegative")
		}
	}
	return nil
}

func mapChange[A, B any](change Change[A], f func(A) B) Change[B] {
	value := Change[B]{set: change.set}
	if change.value != nil {
		value.value = new(f(*change.value))
	}
	return value
}

type agentField struct {
	key        string
	set, clear bool
	value      any
}

func field[T any](key string, change Change[T]) agentField {
	return agentField{key: key, set: change.set, clear: change.value == nil, value: change.value}
}

func applyAgentChanges(doc *delta.Object, fields ...agentField) error {
	for _, field := range fields {
		if !field.set {
			continue
		}
		if field.clear {
			if err := doc.Delete(field.key); err != nil {
				return err
			}
			continue
		}
		value, err := durable.ToJSONValue(field.value)
		if err != nil {
			return err
		}
		if err := doc.Set(field.key, value); err != nil {
			return err
		}
	}
	return nil
}

func extensionKeys(items []*durable.Extension) []string {
	result := make([]string, 0, len(items))
	for _, item := range items {
		result = append(result, item.Name)
	}
	return result
}
func toolKeys(items []*durable.ToolRegistration) []string {
	result := make([]string, 0, len(items))
	for _, item := range items {
		result = append(result, item.Name)
	}
	return result
}
func toolSelection(value ToolChange) Selection {
	if value.Edit != nil {
		return Selection{Add: toolKeys(value.Edit.Add), Remove: toolKeys(value.Edit.Remove)}
	}
	return Selection{Names: toolKeys(value.List)}
}

func resolveAgent(ctx context.Context, state AgentState, registry durable.RegistrySnapshot, defaults []*durable.Extension) durable.Agent {
	agent := durable.Agent{
		Model: state.Model, ThinkingLevel: state.ThinkingLevel, Instructions: state.Instructions,
		Cwd: state.Cwd, MaxTurns: state.MaxTurns, Compaction: state.Compaction,
	}
	if defaults == nil {
		defaults = registry.Installed()
	}
	names := extensionKeys(defaults)
	if selection := state.Extensions; selection != nil {
		if selection.Names != nil {
			names = selection.Names
		} else {
			names = append(names, selection.Add...)
			names = slices.DeleteFunc(names, func(name string) bool { return slices.Contains(selection.Remove, name) })
		}
	}
	tools := NewOrderedMap[*durable.ToolRegistration]()
	sections := NewOrderedMap[*durable.PromptSection]()
	selected := make(map[string]bool)
	for _, name := range names {
		extension := registry.Extension(name)
		if extension == nil || selected[name] {
			continue
		}
		selected[name] = true
		agent.Extensions = append(agent.Extensions, extension)
		for _, tool := range extension.Tools {
			if tool.Namespace == nil && extension.Namespace != nil {
				copyTool := *tool
				copyTool.Namespace = extension.Namespace
				tool = &copyTool
			}
			tools.Set(tool.Name, tool)
		}
		for _, section := range extension.Sections {
			sections.Set(section.Key, section)
		}
	}
	for _, extension := range agent.Extensions {
		for _, wrap := range extension.Wraps {
			switch wrap := wrap.(type) {
			case durable.ToolWrap:
				if tool, ok := tools.Get(wrap.Tool); ok {
					tools.Set(wrap.Tool, wrapCompositeTool(tool, wrap.Wrap))
				}
			case durable.SectionWrap:
				if section, ok := sections.Get(wrap.Section); ok {
					sections.Set(wrap.Section, wrap.Wrap(section))
				}
			}
		}
	}
	model := NewOrderedMap[*durable.ToolRegistration]()
	for _, tool := range selectTools(tools, state.Tools) {
		// Check only the winning registration. Revocation must not expose a shadowed tool.
		if tool.Available != nil && !tool.Available(ctx) {
			continue
		}
		if canCall(tool, durable.CallerTools) {
			agent.Callable = append(agent.Callable, tool)
		}
		if canCall(tool, durable.CallerModel) {
			model.Set(tool.Name, tool)
		}
	}
	selection := state.ModelTools
	if selection != nil && selection.Names != nil {
		agent.Tools = selectTools(model, selection)
	} else {
		for _, tool := range selectTools(model, selection) {
			if !tool.Deferred {
				agent.Tools = append(agent.Tools, tool)
			}
		}
		if selection != nil {
			for _, name := range selection.Add {
				if tool, ok := model.Get(name); ok && tool.Deferred && !slices.Contains(selection.Remove, name) && !slices.Contains(agent.Tools, tool) {
					agent.Tools = append(agent.Tools, tool)
				}
			}
		}
	}
	for _, tool := range model.Values() {
		if tool.Deferred && !slices.Contains(agent.Tools, tool) {
			agent.Deferred = append(agent.Deferred, tool)
		}
	}
	if state.Instructions != nil {
		sections.Set("instructions", Section("instructions", func(context.Context, durable.PromptInput) (*string, error) {
			return state.Instructions, nil
		}))
	}
	agent.Sections = sections.Values()
	return agent
}

func selectTools(tools *OrderedMap[*durable.ToolRegistration], selection *Selection) []*durable.ToolRegistration {
	if selection == nil {
		return tools.Values()
	}
	if selection.Names == nil {
		return slices.DeleteFunc(tools.Values(), func(tool *durable.ToolRegistration) bool {
			return slices.Contains(selection.Remove, tool.Name)
		})
	}
	var result []*durable.ToolRegistration
	for _, name := range selection.Names {
		if tool, ok := tools.Get(name); ok && !slices.Contains(result, tool) {
			result = append(result, tool)
		}
	}
	return result
}

func canCall(tool *durable.ToolRegistration, caller durable.ToolCaller) bool {
	if tool.Callers == nil {
		return true
	}
	return slices.Contains(tool.Callers, caller)
}

type ExtensionSelection = Selection

func ResolveAgent(state *AgentState, registry durable.RegistrySnapshot, settings durable.Settings, _ func(error, string)) durable.Agent {
	if state == nil {
		state = &AgentState{}
	}
	return resolveAgent(context.Background(), *state, registry, settings.Extensions)
}

func addModelTools(tx durable.Tx, id durable.ConversationID, names []string) error {
	if len(names) == 0 {
		return nil
	}
	doc, err := durable.TxDoc(tx, AgentDoc, id)
	if err != nil {
		return err
	}
	state, err := durable.DecodeDoc[AgentState](doc.Snapshot())
	if err != nil {
		return err
	}
	selection := Selection{}
	if state.ModelTools != nil {
		selection = *state.ModelTools
	}
	if selection.Names != nil {
		for _, name := range names {
			if !slices.Contains(selection.Names, name) {
				selection.Names = append(selection.Names, name)
			}
		}
	} else {
		for _, name := range names {
			selection.Remove = slices.DeleteFunc(selection.Remove, func(existing string) bool { return existing == name })
			if !slices.Contains(selection.Add, name) {
				selection.Add = append(selection.Add, name)
			}
		}
	}
	value, err := durable.ToJSONValue(selection)
	if err != nil {
		return err
	}
	return doc.Set("modelTools", value)
}
