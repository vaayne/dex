package engine

import (
	"maps"

	"github.com/vaayne/dex/harness/ai"
)

// MediaModels reads the local directory without discovery or inference.
func (c *Catalog) MediaModels(directory string) map[string]ai.ModelConfig {
	d := c.directory()
	m := d.ImageModels(directory)
	maps.Copy(m, d.AudioModels(directory))
	// Only fill gaps in the bundled OpenAI directory. A chat-only or
	// incompatible declaration must disable the preset.
	if directory == "openai" {
		declared := d.Models(directory)
		for id, op := range map[string]ai.Operation{"gpt-image-2": ai.ImageGenerationAndEdit, "gpt-4o-mini-transcribe": ai.Transcription, "gpt-4o-mini-tts": ai.SpeechSynthesis} {
			if _, exists := declared[id]; !exists {
				m[id] = ai.ModelConfig{Operation: op}
			}
		}
	}
	return m
}
