package host

import (
	"errors"
	"testing"

	"github.com/hansshaw/OpenNovel/internal/bootstrap"
)

func TestReconfigureModelsRejectsActiveWorkIncludingPausedEngine(t *testing.T) {
	for _, state := range []string{"running", "paused-engine", "cocreating", "exclusive", "closing"} {
		t.Run(state, func(t *testing.T) {
			h, _ := newModelConfigTestHost(t)
			switch state {
			case "running":
				h.lifecycle = lifecycleRunning
			case "paused-engine":
				h.lifecycle = lifecyclePaused
				h.engine = &engine{running: true}
			case "cocreating":
				h.cocreating = true
			case "exclusive":
				h.exclusive = "导入"
			case "closing":
				h.closing = true
			}
			persisted := false
			err := h.ReconfigureModels(bootstrap.CloneConfig(h.cfg), func() error {
				persisted = true
				return nil
			})
			if !errors.Is(err, ErrModelConfigurationBusy) || persisted {
				t.Fatalf("active work accepted or persisted, err = %v, persisted = %v", err, persisted)
			}
		})
	}
}

func TestSmallModelPlannerReadsChapterTargetAtEngineStart(t *testing.T) {
	h := newSimulationHost(t, "http://127.0.0.1:1/v1", nil)
	cfg := bootstrap.CloneConfig(h.cfg)
	cfg.SmallModelMode = true
	if err := h.ReconfigureModels(cfg, nil); err != nil {
		t.Fatal(err)
	}
	before, ok := h.engine.workers.AgentConfig("architect_long")
	if !ok || before.MaxTurns >= 240 {
		t.Fatalf("unexpected initial plan limit %d", before.MaxTurns)
	}
	if err := h.recordExplicitBookTarget("请创作一本共 240 章的小说"); err != nil {
		t.Fatal(err)
	}
	if !h.startEngine(nil) {
		t.Fatal("engine did not start")
	}
	after, _ := h.engine.workers.AgentConfig("architect_long")
	if after.MaxTurns < 240 {
		t.Fatalf("late project target did not reach batch planner: %d turns", after.MaxTurns)
	}
}
