package runtime

import (
	"errors"
	"strings"

	"github.com/Cnkore007/Linyan/internal/core"
)

const (
	ConfiguredOllamaID      = "configured-ollama"
	ConfiguredMLXID         = "configured-mlx"
	ConfiguredExternalID    = "configured-external"
	ExternalInferenceAction = "external_inference"
	maxPromptBytes          = 16 << 10
)

// IsConfiguredModel reports whether a receipt belongs to an explicitly configured model.
func IsConfiguredModel(id string) bool {
	return id == ConfiguredOllamaID || id == ConfiguredMLXID || id == ConfiguredExternalID
}

// ConfiguredPrompt retrieves only the explicitly supplied task text.
func ConfiguredPrompt(req core.CapabilityRequest) (string, error) {
	prompt, _ := req.Inputs["prompt"].(string)
	if strings.TrimSpace(prompt) == "" || len(prompt) > maxPromptBytes {
		return "", errors.New("model prompt must contain 1 to 16384 bytes of task text")
	}
	return prompt, nil
}
