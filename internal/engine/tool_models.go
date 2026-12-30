package engine

import (
	"github.com/vaayne/dex/harness/ai"
)

// MediaModels reads one local snapshot. A declared but incompatible ID
// reserves its name and prevents a preset from granting an operation.
func (c *Catalog) MediaModels(directory string) map[string]ai.ModelConfig {
	d := c.directory()
	m := map[string]ai.ModelConfig{}
	declared := d.MediaModelDeclarations(directory)
	for id, op := range declared {
		if op != "" {
			m[id] = ai.ModelConfig{Operation: op}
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
