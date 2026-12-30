package engine

import (
	"maps"

	"github.com/vaayne/dex/harness/ai"
)

// MediaModels reads one local snapshot. A declared but incompatible ID
// reserves its name and prevents a preset from granting an operation.
func (c *Catalog) MediaModels(directory string) map[string]ai.ModelConfig {
	d := c.directory()
	m := map[string]ai.ModelConfig{}
	var declared map[string]ai.Operation
	if source, ok := any(d).(interface {
		MediaModelDeclarations(string) map[string]ai.Operation
	}); ok {
		declared = source.MediaModelDeclarations(directory)
		for id, op := range declared {
			if op != "" {
				m[id] = ai.ModelConfig{Operation: op}
			}
		}
	} else {
		// Remove this branch after #984. Older catalogs discard unsupported
		// declarations. Only the bundled offline fixture has known gaps.
		maps.Copy(m, d.ImageModels(directory))
		maps.Copy(m, d.AudioModels(directory))
		if c.modelsDev == nil || !c.modelsDev.bundledOnly {
			return m
		}
		declared = map[string]ai.Operation{}
		for id := range d.Models(directory) {
			declared[id] = ""
		}
		for id := range m {
			declared[id] = m[id].Operation
		}
	}
	if directory == "openai" && declared != nil {
		for id, op := range map[string]ai.Operation{"gpt-image-2": ai.ImageGenerationAndEdit, "gpt-4o-mini-transcribe": ai.Transcription, "gpt-4o-mini-tts": ai.SpeechSynthesis} {
			if _, exists := declared[id]; !exists {
				m[id] = ai.ModelConfig{Operation: op}
			}
		}
	}
	return m
}
