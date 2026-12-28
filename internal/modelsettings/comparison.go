package modelsettings

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/Cnkore007/Linyan/internal/device"
	"github.com/Cnkore007/Linyan/internal/store"
)

var (
	ErrComparisonInput = errors.New("请选择不同的本地模型，以及可核验的历史周报版本")
	ErrComparisonStale = errors.New("模型设置或历史样本已变更，请重新对照")
	ErrComparisonBusy  = errors.New("模型对照正在进行")
	ErrComparisonGate  = errors.New("请先审阅通过核验的新旧模型对照并确认切换")
)

const maxComparisonSamples = 5

type SampleRef struct {
	TaskID     string `json:"task_id"`
	ArtifactID string `json:"artifact_id"`
	Version    int    `json:"version"`
}

type Comparison struct {
	ID        string             `json:"comparison_id"`
	Old       Local              `json:"old"`
	Candidate Local              `json:"candidate"`
	Eligible  bool               `json:"eligible"`
	Samples   []ComparisonSample `json:"samples"`
}

type ComparisonSample struct {
	Sample    SampleRef       `json:"sample"`
	Old       ComparisonTrial `json:"old"`
	Candidate ComparisonTrial `json:"candidate"`
}

type ComparisonTrial struct {
	Passed   bool             `json:"passed"`
	Checks   ComparisonChecks `json:"checks"`
	Plan     []string         `json:"plan,omitempty"`
	Draft    string           `json:"draft,omitempty"`
	Findings []string         `json:"findings,omitempty"`
	complete bool
}

type ComparisonChecks struct {
	Rules                bool `json:"rules"`
	Evidence             bool `json:"evidence"`
	Plan                 bool `json:"plan"`
	NegativeInstructions bool `json:"negative_instructions"`
}

type ModelRollback struct {
	SwitchID string `json:"switch_id"`
	Previous Local  `json:"previous"`
}

type ModelQuality struct {
	Model  Local `json:"model"`
	Trials int   `json:"trials"`
	Passed int   `json:"passed"`
}

type pendingComparison struct {
	id        string
	candidate Local
	samples   []SampleRef
	bindings  [][32]byte
	oldPassed int
}

// Compare runs both local models independently without changing the router or task store.
func (s *Service) Compare(ctx context.Context, db *store.Store, candidate Local, refs []SampleRef) (Comparison, error) {
	if !s.comparisonMu.TryLock() {
		return Comparison{}, ErrComparisonBusy
	}
	defer s.comparisonMu.Unlock()
	local, err := device.ValidateLocalRuntime(candidate.RuntimeConfig())
	if err != nil || local.Model == "" || (local.Runtime != device.RuntimeOllama && local.Runtime != device.RuntimeMLX) {
		return Comparison{}, ErrComparisonInput
	}
	candidate = Local{Runtime: local.Runtime, Endpoint: local.Endpoint, Model: local.Model}

	s.mu.Lock()
	old, revision := s.state.Local, s.revision
	if s.state.Mode != ModeLocal || old.Model == "" || old == candidate {
		s.mu.Unlock()
		return Comparison{}, ErrComparisonInput
	}
	s.pendingComparison = nil
	s.mu.Unlock()

	samples, bindings, err := loadComparisonSamples(ctx, db, refs)
	if err != nil {
		return Comparison{}, err
	}
	result := Comparison{ID: rand.Text(), Old: old, Candidate: candidate, Eligible: true}
	oldPassed := 0
	for i, sample := range samples {
		oldTrial := runComparisonTrial(ctx, sample, old)
		candidateTrial := runComparisonTrial(ctx, sample, candidate)
		if err := ctx.Err(); err != nil {
			return Comparison{}, err
		}
		if oldTrial.Passed {
			oldPassed++
		}
		result.Samples = append(result.Samples, ComparisonSample{Sample: refs[i], Old: oldTrial, Candidate: candidateTrial})
		result.Eligible = result.Eligible && oldTrial.complete && candidateTrial.Passed
	}

	if err := revalidateComparisonSamples(ctx, db, refs, bindings); err != nil {
		return Comparison{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revision != revision {
		return Comparison{}, ErrComparisonStale
	}
	if result.Eligible {
		s.pendingComparison = &pendingComparison{
			id: result.ID, candidate: candidate, samples: append([]SampleRef(nil), refs...), bindings: bindings, oldPassed: oldPassed,
		}
	}
	return result, nil
}

func (s *Service) ActivateComparedModel(ctx context.Context, db *store.Store, id string, confirmed bool) (Settings, error) {
	if id == "" || !confirmed {
		return Settings{}, ErrComparisonGate
	}
	s.mu.Lock()
	pending := s.pendingComparison
	s.mu.Unlock()
	if pending == nil || pending.id != id {
		return Settings{}, ErrComparisonStale
	}
	var activated Settings
	var saved bool
	err := db.AssetTransaction(ctx, func(tx *store.Store) error {
		if err := revalidateComparisonSamples(ctx, tx, pending.samples, pending.bindings); err != nil {
			return err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.pendingComparison != pending || ctx.Err() != nil {
			return ErrComparisonStale
		}
		next := s.state
		next.Rollback = &ModelRollback{SwitchID: pending.id, Previous: next.Local}
		next.ComparisonQuality = maps.Clone(next.ComparisonQuality)
		if next.ComparisonQuality == nil {
			next.ComparisonQuality = make(map[string]ModelQuality)
		}
		addComparisonQuality(next.ComparisonQuality, next.Local, len(pending.samples), pending.oldPassed)
		next.Local = pending.candidate
		addComparisonQuality(next.ComparisonQuality, next.Local, len(pending.samples), len(pending.samples))
		var err error
		activated, err = s.commitComparisonLocked(next)
		saved = err == nil
		return err
	})
	// Cancellation can close the read transaction after settings were persisted.
	if saved {
		return activated, nil
	}
	return Settings{}, err
}

func revalidateComparisonSamples(ctx context.Context, db *store.Store, refs []SampleRef, before [][32]byte) error {
	_, after, err := loadComparisonSamples(ctx, db, refs)
	if errors.Is(err, ErrComparisonInput) || (err == nil && !slices.Equal(before, after)) {
		return ErrComparisonStale
	}
	return err
}

func (s *Service) RollbackComparedModel(id string) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Mode != ModeLocal || s.state.Rollback == nil || id != s.state.Rollback.SwitchID {
		return Settings{}, ErrComparisonStale
	}
	next := s.state
	next.Local = next.Rollback.Previous
	next.Rollback = nil
	return s.commitComparisonLocked(next)
}

func (s *Service) commitComparisonLocked(next persisted) (Settings, error) {
	if err := writeSettings(s.path, next); err != nil {
		return Settings{}, err
	}
	s.state = next
	s.invalidateComparisonLocked()
	s.applyLocked()
	return s.viewLocked(), nil
}

func (s *Service) invalidateComparisonLocked() {
	s.revision++
	s.pendingComparison = nil
}

func addComparisonQuality(quality map[string]ModelQuality, model Local, trials, passed int) {
	key := fmt.Sprintf("%q/%q/%q", model.Runtime, model.Endpoint, model.Model)
	value := quality[key]
	value.Model = model
	value.Trials += trials
	value.Passed += passed
	quality[key] = value
}

func runComparisonTrial(ctx context.Context, sample comparisonInput, model Local) ComparisonTrial {
	cfg := model.RuntimeConfig()
	cfg.Timeout = 90 * time.Second
	text, err := device.GenerateLocal(ctx, cfg, sample.prompt)
	if err != nil {
		return ComparisonTrial{Findings: []string{"runtime_unavailable"}}
	}
	return scoreComparisonTrial(sample, text)
}
