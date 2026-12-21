package antigravity

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/internal/jsonx"
)

// Model is one model entry returned by Agy's ACP configuration options.
type Model struct {
	ID                      string   `json:"id"`
	DisplayName             string   `json:"displayName,omitempty"`
	Default                 bool     `json:"default,omitempty"`
	EffortLevels            []string `json:"effortLevels,omitempty"`
	DefaultEffort           string   `json:"defaultEffort,omitempty"`
	EffortUnavailableReason string   `json:"effortUnavailableReason,omitempty"`
}

func withoutEffort(entry Model) Model {
	entry.EffortLevels = nil
	entry.DefaultEffort = ""
	entry.EffortUnavailableReason = ""
	return entry
}

func modelOption(response map[string]any) map[string]any {
	for _, raw := range asAnySlice(response["configOptions"]) {
		option := jsonx.Map(raw)
		if jsonx.String(option["id"]) == "model" {
			return option
		}
	}
	return nil
}

func thoughtLevelOption(response map[string]any) map[string]any {
	for _, raw := range asAnySlice(response["configOptions"]) {
		option := jsonx.Map(raw)
		if jsonx.String(option["category"]) == "thought_level" {
			return option
		}
	}
	return nil
}

func optionValues(option map[string]any) []string {
	if option == nil {
		return nil
	}
	var out []string
	for _, raw := range asAnySlice(option["options"]) {
		entry := jsonx.Map(raw)
		value := strings.TrimSpace(jsonx.String(entry["value"]))
		if value != "" && !slices.Contains(out, value) {
			out = append(out, value)
		}
	}
	return out
}

func configOption(response map[string]any, configID string) map[string]any {
	for _, raw := range asAnySlice(response["configOptions"]) {
		option := jsonx.Map(raw)
		if jsonx.String(option["id"]) == configID {
			return option
		}
	}
	return nil
}

func configOptionCurrent(response map[string]any, configID string) string {
	return strings.TrimSpace(jsonx.String(configOption(response, configID)["currentValue"]))
}

func acpReportedModel(frame map[string]any) string {
	if frame == nil {
		return ""
	}
	if option := modelOption(frame); option != nil {
		if value := strings.TrimSpace(jsonx.String(option["currentValue"])); value != "" {
			return value
		}
	}
	if models := jsonx.Map(frame["models"]); models != nil {
		if current := strings.TrimSpace(jsonx.String(models["currentModelId"])); current != "" {
			return current
		}
	}
	if meta := jsonx.Map(frame["_meta"]); meta != nil {
		if model := strings.TrimSpace(jsonx.String(meta["model"])); model != "" {
			return model
		}
	}
	return ""
}

func acpReportedEffort(frame map[string]any) string {
	if option := thoughtLevelOption(frame); option != nil {
		return strings.TrimSpace(jsonx.String(option["currentValue"]))
	}
	return ""
}

func acpEffortEvents(frame map[string]any) []contract.EventBody {
	if frame == nil {
		return nil
	}
	if effort := acpReportedEffort(frame); effort != "" {
		return []contract.EventBody{{Kind: "effort", Effort: rawJSONString(effort)}}
	}
	if len(asAnySlice(frame["configOptions"])) > 0 {
		return []contract.EventBody{{Kind: "effort", Effort: []byte("null")}}
	}
	return nil
}

func projectAntigravityModels(response map[string]any) []Model {
	selector := modelOption(response)
	if selector == nil {
		return nil
	}
	current := strings.TrimSpace(jsonx.String(selector["currentValue"]))
	thought := thoughtLevelOption(response)
	effortLevels := optionValues(thought)
	defaultEffort := strings.TrimSpace(jsonx.String(thought["currentValue"]))
	entries := make([]Model, 0)
	for _, raw := range asAnySlice(selector["options"]) {
		option := jsonx.Map(raw)
		id := strings.TrimSpace(jsonx.String(option["value"]))
		if id == "" {
			continue
		}
		displayName := strings.TrimSpace(jsonx.String(option["name"]))
		entry := Model{ID: id}
		if displayName != "" && displayName != id {
			entry.DisplayName = displayName
		}
		if id == current {
			entry.Default = true
			if len(effortLevels) > 0 {
				entry.EffortLevels = slices.Clone(effortLevels)
			}
			if defaultEffort != "" && slices.Contains(effortLevels, defaultEffort) {
				entry.DefaultEffort = defaultEffort
			}
		}
		entries = append(entries, entry)
	}
	levels := map[string][]string{}
	bareModels := map[string]bool{}
	unparsed := make([]Model, 0)
	available := asAnySlice(jsonx.Map(response["models"])["availableModels"])
	for _, raw := range available {
		item := jsonx.Map(raw)
		id := strings.TrimSpace(jsonx.String(item["modelId"]))
		if id == "" {
			continue
		}
		if index := slices.IndexFunc(entries, func(entry Model) bool { return entry.ID == id }); index >= 0 {
			bareModels[id] = true
			continue
		}
		candidates := make([]Model, 0, 1)
		for _, entry := range entries {
			if strings.HasPrefix(id, entry.ID+"-") && len(id) > len(entry.ID)+1 {
				candidates = append(candidates, entry)
			}
		}
		if len(candidates) == 1 {
			family := candidates[0]
			suffix := id[len(family.ID)+1:]
			if !slices.Contains(levels[family.ID], suffix) {
				levels[family.ID] = append(levels[family.ID], suffix)
			}
			continue
		}
		if slices.IndexFunc(unparsed, func(entry Model) bool { return entry.ID == id }) >= 0 {
			continue
		}
		entry := Model{ID: id, EffortUnavailableReason: "Native model entry could not be associated with a unique model and effort."}
		if displayName := strings.TrimSpace(jsonx.String(item["name"])); displayName != "" && displayName != id {
			entry.DisplayName = displayName
		}
		unparsed = append(unparsed, entry)
	}
	hasEfforts := len(levels) > 0 || thought != nil
	result := make([]Model, 0, len(entries)+len(unparsed))
	for _, entry := range entries {
		if entry.EffortLevels != nil {
			result = append(result, entry)
			continue
		}
		if menu, ok := levels[entry.ID]; ok {
			entry.EffortLevels = menu
			result = append(result, entry)
			continue
		}
		if hasEfforts && !bareModels[entry.ID] {
			entry.EffortUnavailableReason = "Native catalog did not expose this model's effort menu."
		}
		result = append(result, entry)
	}
	return append(result, unparsed...)
}

func antigravityListModels(ctx context.Context, install Installation, cwd string, env []string, timeout time.Duration) ([]Model, error) {
	if timeout <= 0 || timeout == defaultCommandTimeout {
		timeout = defaultCommandTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client, err := startACP(runCtx, install.Command, cwd, env, nil, install.Version)
	if err != nil {
		return nil, err
	}
	graceful := false
	sessionID := ""
	defer func() {
		if sessionID != "" && !graceful {
			// The lister owns this throwaway session; kill on every failure path.
			client.closeProcess(false)
			return
		}
		client.closeProcess(true)
	}()
	initialized, err := initializeACP(runCtx, client)
	if err != nil {
		return nil, err
	}
	raw, err := client.request(runCtx, "session/new", map[string]any{"cwd": cwd, "mcpServers": []any{}})
	if err != nil {
		return nil, err
	}
	opened := jsonx.DecodeParams(raw)
	sessionID = jsonx.String(opened["sessionId"])
	if sessionID == "" {
		return nil, errors.New("ACP session/new returned no session id")
	}
	client.bindSession(sessionID)
	models, err := readAntigravityModelMenus(runCtx, client, opened, sessionID, timeout)
	if err != nil {
		return nil, err
	}
	graceful = true
	if hasCapability(jsonx.Map(jsonx.Map(initialized["agentCapabilities"])["sessionCapabilities"])["close"]) {
		closeCtx, closeCancel := context.WithTimeout(ctx, 2*time.Second)
		_, _ = client.request(closeCtx, "session/close", map[string]any{"sessionId": sessionID})
		closeCancel()
	}
	// Stop the process tree before attempting best-effort conversation cleanup.
	client.closeProcess(true)
	if semverAtLeast(install.Version, "1.5.19") && antigravityUsesDefaultState(env) && sessionID != "" {
		cleanCtx, cleanCancel := context.WithTimeout(ctx, min(timeout, 5*time.Second))
		_ = runExecutable(cleanCtx, install.Command, cwd, antigravityEnvironment(env), "conversations", "clean", "--yes", sessionID)
		cleanCancel()
	}
	return models, nil
}

func hasCapability(value any) bool {
	if flag, ok := value.(bool); ok {
		return flag
	}
	return jsonx.Map(value) != nil
}

func initializeACP(ctx context.Context, client *acpClient) (map[string]any, error) {
	raw, err := client.request(ctx, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"fs":       map[string]any{"readTextFile": false, "writeTextFile": false},
			"terminal": true,
		},
		"clientInfo": map[string]any{"name": "oar", "version": "0.0.0"},
	})
	if err != nil {
		return nil, err
	}
	response := jsonx.DecodeParams(raw)
	client.emitValueFrame("initialize", response, handshakeEvents(response))
	return response, nil
}

func readAntigravityModelMenus(ctx context.Context, client *acpClient, opened map[string]any, sessionID string, timeout time.Duration) ([]Model, error) {
	fallback := projectAntigravityModels(opened)
	if fallback == nil {
		return nil, errors.New("this agy CLI build returns no model config option on session/new")
	}
	selector := modelOption(opened)
	original := strings.TrimSpace(jsonx.String(selector["currentValue"]))
	ids := map[string]bool{}
	for _, value := range optionValues(selector) {
		ids[value] = true
	}
	thought := thoughtLevelOption(opened)
	originalEffort := strings.TrimSpace(jsonx.String(thought["currentValue"]))
	restorable := sessionID != "" && original != "" && ids[original]
	if restorable && thought != nil {
		restorable = strings.TrimSpace(jsonx.String(thought["id"])) != "" && originalEffort != "" && slices.Contains(optionValues(thought), originalEffort)
	}
	if !restorable {
		return fallback, nil
	}
	requestTimeout := timeout
	if requestTimeout <= 0 || requestTimeout == defaultCommandTimeout {
		requestTimeout = 15 * time.Second
	}
	setOption := func(configID, value string) (map[string]any, error) {
		callCtx, cancel := context.WithTimeout(ctx, requestTimeout)
		defer cancel()
		return client.setConfigOption(callCtx, sessionID, configID, value, false)
	}
	result := make([]Model, 0, len(fallback))
	attempted := false
	for _, entry := range fallback {
		if !ids[entry.ID] {
			result = append(result, entry)
			continue
		}
		clean := withoutEffort(entry)
		first := !attempted
		attempted = true
		response, err := setOption("model", entry.ID)
		if err != nil {
			if first && isMethodNotFound(err) {
				return fallback, nil
			}
			clean.EffortUnavailableReason = "Native model selection did not return a confirmed effort menu."
			result = append(result, clean)
			continue
		}
		if configOptionCurrent(response, "model") != entry.ID {
			clean.EffortUnavailableReason = "Native model selection did not return a confirmed effort menu."
			result = append(result, clean)
			continue
		}
		menu := optionValues(thoughtLevelOption(response))
		if thoughtLevelOption(response) != nil && len(menu) == 0 {
			clean.EffortUnavailableReason = "Native model selection did not return a confirmed effort menu."
			result = append(result, clean)
			continue
		}
		if thoughtLevelOption(response) == nil {
			result = append(result, clean)
			continue
		}
		clean.EffortLevels = menu
		if entry.ID == original && originalEffort != "" && slices.Contains(menu, originalEffort) {
			clean.DefaultEffort = originalEffort
		}
		result = append(result, clean)
	}
	if attempted {
		modelResponse, err := setOption("model", original)
		if err != nil {
			return nil, fmt.Errorf("antigravity model listing could not confirm restoration of the original selection: %w", err)
		}
		if configOptionCurrent(modelResponse, "model") != original {
			return nil, errors.New("antigravity model listing could not confirm restoration of the original selection")
		}
		if originalEffort == "" {
			if thoughtLevelOption(modelResponse) != nil {
				return nil, errors.New("antigravity model listing could not confirm restoration of the original selection")
			}
		} else {
			option := thoughtLevelOption(modelResponse)
			if option == nil || !slices.Contains(optionValues(option), originalEffort) {
				return nil, errors.New("antigravity model listing could not confirm restoration of the original selection")
			}
			effortID := strings.TrimSpace(jsonx.String(option["id"]))
			if effortID == "" {
				return nil, errors.New("antigravity model listing could not confirm restoration of the original selection")
			}
			effortResponse, err := setOption(effortID, originalEffort)
			if err != nil {
				return nil, fmt.Errorf("antigravity model listing could not confirm restoration of the original selection: %w", err)
			}
			if configOptionCurrent(effortResponse, "model") != original || acpReportedEffort(effortResponse) != originalEffort {
				return nil, errors.New("antigravity model listing could not confirm restoration of the original selection")
			}
		}
	}
	return result, nil
}

func isMethodNotFound(err error) bool {
	if rpc, ok := errors.AsType[*acpRPCError](err); ok {
		return rpc.Code == -32601 || strings.Contains(strings.ToLower(rpc.Message), "method not found")
	}
	return false
}

func configureSessionModel(ctx context.Context, client *acpClient, sessionID string, opened map[string]any, requestedModel, requestedEffort string, timeout time.Duration) error {
	if requestedModel == "" && requestedEffort == "" {
		return nil
	}
	requestTimeout := timeout
	if requestTimeout <= 0 || requestTimeout == defaultCommandTimeout {
		requestTimeout = 15 * time.Second
	}
	setModel := func(model string) (map[string]any, error) {
		callCtx, cancel := context.WithTimeout(ctx, requestTimeout)
		defer cancel()
		response, err := client.setConfigOption(callCtx, sessionID, "model", model, true)
		if err != nil {
			return nil, err
		}
		if acpReportedModel(response) != model {
			return nil, &modelConfirmationError{
				message:   fmt.Sprintf("ACP config_option_update left model at %s although %s was requested", cmpOr(acpReportedModel(response), "an unreported value"), model),
				requested: model, reported: acpReportedModel(response),
			}
		}
		return response, nil
	}
	setEffort := func(configID, effort string, model string) (map[string]any, error) {
		callCtx, cancel := context.WithTimeout(ctx, requestTimeout)
		defer cancel()
		response, err := client.setConfigOption(callCtx, sessionID, configID, effort, true)
		if err != nil {
			return nil, fmt.Errorf("session/set_config_option %s=%s was refused: %w", configID, effort, err)
		}
		if model != "" && acpReportedModel(response) != model {
			return nil, &modelConfirmationError{
				message:   fmt.Sprintf("ACP config_option_update left model at %s although %s was requested", cmpOr(acpReportedModel(response), "an unreported value"), model),
				requested: model, reported: acpReportedModel(response),
			}
		}
		if acpReportedEffort(response) != effort {
			return nil, fmt.Errorf("session/set_config_option left %s at %s although effort %s was requested", configID, cmpOr(acpReportedEffort(response), "an unreported value"), effort)
		}
		return response, nil
	}
	targetModel := requestedModel
	targetEffort := requestedEffort
	selector := modelOption(opened)
	catalog := optionValues(selector)
	if requestedModel != "" && !slices.Contains(catalog, requestedModel) {
		candidates := make([]string, 0, 1)
		for _, model := range catalog {
			if strings.HasPrefix(requestedModel, model+"-") && len(requestedModel) > len(model)+1 {
				candidates = append(candidates, model)
			}
		}
		if len(candidates) != 1 {
			return &modelConfirmationError{
				message:   fmt.Sprintf("Antigravity could not confirm model %s; native model=%s, thought_level=%s", requestedModel, cmpOr(acpReportedModel(opened), "unreported"), cmpOr(acpReportedEffort(opened), "unreported")),
				requested: requestedModel, reported: acpReportedModel(opened),
			}
		}
		targetModel = candidates[0]
		suffix := requestedModel[len(targetModel)+1:]
		if requestedEffort != "" && requestedEffort != suffix {
			return fmt.Errorf("unsupported session option effort: effort %s conflicts with %s in model %s", requestedEffort, suffix, requestedModel)
		}
		targetEffort = suffix
	}
	var selected map[string]any
	if targetModel != "" {
		response, err := setModel(targetModel)
		if err != nil {
			return err
		}
		selected = response
	} else {
		selected = opened
	}
	if targetEffort != "" {
		option := thoughtLevelOption(selected)
		if option == nil {
			return fmt.Errorf("unsupported session option effort: session/set_config_option advertises no thought_level config option, so effort %s cannot be applied", targetEffort)
		}
		configID := strings.TrimSpace(jsonx.String(option["id"]))
		if configID == "" {
			return fmt.Errorf("unsupported session option effort: thought_level config option has no id")
		}
		if targetModel != "" && !slices.Contains(optionValues(option), targetEffort) {
			return &modelConfirmationError{
				message:   fmt.Sprintf("Antigravity could not confirm effort %s for model %s", targetEffort, targetModel),
				requested: requestedModel, reported: acpReportedModel(selected),
			}
		}
		if _, err := setEffort(configID, targetEffort, targetModel); err != nil {
			return err
		}
	}
	return nil
}

func cmpOr(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}
