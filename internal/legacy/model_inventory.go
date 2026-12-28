package legacy

import (
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/device"
	"github.com/Cnkore007/Linyan/internal/modelsettings"
)

// ModelInventoryEntry identifies a local runtime model without storing its
// endpoint, weights, credentials, or activation state.
type ModelInventoryEntry struct {
	Runtime     string `json:"runtime"`
	ID          string `json:"id"`
	Version     string `json:"version,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	Acquisition string `json:"acquisition"`
}

var portableModelID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}(?::[A-Za-z0-9][A-Za-z0-9_.-]{0,127})?$`)

func readModelInventory(ctx context.Context, databasePath string) []ModelInventoryEntry {
	if databasePath == "" || databasePath == ":memory:" {
		return nil
	}
	file, _, err := openRegularFile(filepath.Join(filepath.Dir(databasePath), "model-settings.json"))
	if err != nil {
		return nil
	}
	defer file.Close()
	var config struct {
		Local    modelsettings.Local `json:"local"`
		Rollback *struct {
			Previous modelsettings.Local `json:"previous"`
		} `json:"rollback"`
	}
	if json.NewDecoder(io.LimitReader(file, 1<<20)).Decode(&config) != nil {
		return nil
	}
	configured := []modelsettings.Local{config.Local}
	if config.Rollback != nil {
		configured = append(configured, config.Rollback.Previous)
	}
	var inventory []ModelInventoryEntry
	for _, local := range configured {
		runtime, err := device.ValidateLocalRuntime(local.RuntimeConfig())
		if err != nil || !portableModelID.MatchString(runtime.Model) || len(scanSensitive("", runtime.Model)) != 0 {
			continue
		}
		entry := ModelInventoryEntry{Runtime: runtime.Runtime, ID: runtime.Model, Acquisition: "import_local_model_package"}
		if runtime.Runtime == device.RuntimeOllama {
			runtime.Timeout = time.Second
			probe := device.ProbeLocalRuntime(ctx, runtime)
			if probe.Status == device.RuntimeStatusAvailable {
				entry.ID = probe.Model
				entry.SHA256 = probe.ModelSHA256
			}
			entry.Acquisition = "ollama_reference_or_local_model_package"
		}
		_, entry.Version, _ = strings.Cut(entry.ID, ":")
		inventory = append(inventory, entry)
	}
	return inventory
}
