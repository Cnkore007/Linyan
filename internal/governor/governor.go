package governor

import (
	"sync"
	"time"
)

// Activity represents coarse foreground activity signals (never captures screen, audio content, or titles).
type Activity string

const (
	ActivityMovie        Activity = "movie"
	ActivityMusic        Activity = "music"
	ActivityFeed         Activity = "feed"
	ActivityMeeting      Activity = "meeting"
	ActivityActiveWork   Activity = "active_work"
	ActivityNewlyStopped Activity = "newly_stopped"
	ActivityIdleStable   Activity = "idle_stable"
	ActivitySleep        Activity = "sleep"
)

// ManualMode allows explicit user overrides without bypassing thermal/memory safety limits.
type ManualMode string

const (
	ManualNone            ManualMode = "none"
	ManualForegroundFirst ManualMode = "foreground_first"
	ManualPause30m        ManualMode = "pause_30m"
	ManualAway            ManualMode = "away"
)

// WorkClass classifies incoming tasks for admission control.
type WorkClass string

const (
	WorkControl WorkClass = "control" // pause, cancel, status, save receipt — ALWAYS admitted
	WorkLight   WorkClass = "light"   // small CPU lookup, preference update, tiny receipt write
	WorkHeavy   WorkClass = "heavy"   // local inference, bulk indexing, model load, backup compression
)

// ThermalState mirrors coarse OS thermal pressure.
type ThermalState string

const (
	ThermalNominal  ThermalState = "nominal"
	ThermalFair     ThermalState = "fair"
	ThermalSerious  ThermalState = "serious"
	ThermalCritical ThermalState = "critical"
)

// HeavyMemoryMinMiB is the estimated memory threshold for foreground-protected work.
const HeavyMemoryMinMiB = 512

// Config tunes foreground reserve and hysteresis timers.
type Config struct {
	TotalMemMiB          int           `json:"total_mem_mib"`
	ForegroundReserveMiB int           `json:"foreground_reserve_mib"`
	IdleHysteresis       time.Duration `json:"idle_hysteresis"`
	ResourceStableWindow time.Duration `json:"resource_stable_window"`
	MaxHeavyConcurrency  int           `json:"max_heavy_concurrency"`
}

func DefaultConfig() Config {
	return Config{
		TotalMemMiB:          16384,
		ForegroundReserveMiB: 4096,
		IdleHysteresis:       60 * time.Second,
		ResourceStableWindow: 30 * time.Second,
		MaxHeavyConcurrency:  2,
	}
}

// Signals holds the latest coarse local device measurements.
type Signals struct {
	Activities     []Activity   `json:"activities"`
	FreeMemMiB     int          `json:"free_mem_mib"`
	OnACPower      bool         `json:"on_ac_power"`
	Thermal        ThermalState `json:"thermal"`
	MemoryPressure bool         `json:"memory_pressure"`
	NoInputSince   time.Time    `json:"no_input_since"`
	StableSince    time.Time    `json:"stable_since"`
	ObservedAt     time.Time    `json:"observed_at"`
}

// Status exposes the live admission state to the UI and CLI.
type Status struct {
	EffectiveActivity    Activity     `json:"effective_activity"`
	Activities           []Activity   `json:"activities"`
	ManualMode           ManualMode   `json:"manual_mode"`
	ManualUntil          *time.Time   `json:"manual_until,omitempty"`
	TotalMemMiB          int          `json:"total_mem_mib"`
	FreeMemMiB           int          `json:"free_mem_mib"`
	ForegroundReserveMiB int          `json:"foreground_reserve_mib"`
	InFlightReservedMiB  int          `json:"in_flight_reserved_mib"`
	AvailableNewMiB      int          `json:"available_new_mib"`
	OnACPower            bool         `json:"on_ac_power"`
	Thermal              ThermalState `json:"thermal"`
	MemoryPressure       bool         `json:"memory_pressure"`
	HeavyAllowed         bool         `json:"heavy_allowed"`
	LightAllowed         bool         `json:"light_allowed"`
	BurstDownloadAllowed bool         `json:"burst_download_allowed"`
	ConcurrencyTier      int          `json:"concurrency_tier"`
	Reason               string       `json:"reason"`
	ObservedAt           time.Time    `json:"observed_at"`
}

// AdmissionDecision reports whether a piece of work may start immediately.
type AdmissionDecision struct {
	Admitted        bool   `json:"admitted"`
	AvailableNewMiB int    `json:"available_new_mib"`
	Reason          string `json:"reason"`
}

// Governor enforces foreground-first resource reservation, atomic memory budgets,
// fast shrink, slow step-up, and always-responsive control operations.
type Governor struct {
	mu                 sync.Mutex
	cfg                Config
	signals            Signals
	explicitActivities bool
	nativeAudio        bool
	nativeQuietSince   time.Time
	manualMode         ManualMode
	manualUntil        *time.Time
	reservations       map[string]int
	concurrencyTier    int
	lastStepUpAt       time.Time
	lastThroughput     float64
	nowFn              func() time.Time
}

func New(cfg Config) *Governor {
	if cfg.TotalMemMiB <= 0 {
		cfg.TotalMemMiB = 16384
	}
	if cfg.ForegroundReserveMiB <= 0 {
		cfg.ForegroundReserveMiB = 4096
	}
	if cfg.MaxHeavyConcurrency <= 0 {
		cfg.MaxHeavyConcurrency = 2
	}
	now := time.Now().UTC()
	p := probeSystem()
	total := cfg.TotalMemMiB
	if p.TotalMemMiB > 0 {
		total = p.TotalMemMiB
	}
	free := p.FreeMemMiB
	if free <= 0 {
		free = total / 2
	}
	cfg.TotalMemMiB = total
	return &Governor{
		cfg: cfg,
		signals: Signals{
			Activities:   []Activity{ActivityActiveWork},
			FreeMemMiB:   free,
			OnACPower:    true,
			Thermal:      ThermalNominal,
			NoInputSince: now,
			StableSince:  now,
			ObservedAt:   now,
		},
		manualMode:      ManualNone,
		reservations:    make(map[string]int),
		concurrencyTier: 0,
		nowFn:           func() time.Time { return time.Now().UTC() },
	}
}

// SetClock allows deterministic unit testing of hysteresis windows.
func (g *Governor) SetClock(fn func() time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if fn != nil {
		g.nowFn = fn
	}
}

func activityStrictness(a Activity) int {
	switch a {
	case ActivitySleep:
		return 100
	case ActivityMeeting:
		return 90
	case ActivityMovie:
		return 80
	case ActivityFeed:
		return 70
	case ActivityMusic:
		return 60
	case ActivityNewlyStopped:
		return 50
	case ActivityActiveWork:
		return 40
	case ActivityIdleStable:
		return 10
	default:
		return 40
	}
}

func strictestActivity(acts []Activity) Activity {
	if len(acts) == 0 {
		return ActivityActiveWork
	}
	best := acts[0]
	for _, a := range acts[1:] {
		if activityStrictness(a) > activityStrictness(best) {
			best = a
		}
	}
	return best
}

func containsAct(acts []Activity, target Activity) bool {
	for _, a := range acts {
		if a == target {
			return true
		}
	}
	return false
}

// UpdateSignals applies new coarse signals and shrinks concurrency IMMEDIATELY
// whenever foreground activity or pressure rises.
func (g *Governor) UpdateSignals(s Signals) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.explicitActivities = len(s.Activities) > 0
	g.updateSignalsLocked(s)
}

func (g *Governor) updateSignalsLocked(s Signals) {
	now := g.nowFn()
	if s.ObservedAt.IsZero() {
		s.ObservedAt = now
	}
	if len(s.Activities) == 0 {
		s.Activities = []Activity{ActivityActiveWork}
	}
	s.Activities = append([]Activity(nil), s.Activities...)
	g.signals = s

	if !g.statusLocked(now).HeavyAllowed {
		// Fast shrink: immediately drop heavy concurrency tier.
		g.concurrencyTier = 0
	}
}

// SetManualMode updates the user's quick override mode.
func (g *Governor) SetManualMode(mode ManualMode) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.nowFn()
	g.manualMode = mode
	if mode == ManualPause30m {
		until := now.Add(30 * time.Minute)
		g.manualUntil = &until
		g.concurrencyTier = 0
	} else {
		g.manualUntil = nil
		if mode == ManualForegroundFirst {
			g.concurrencyTier = 0
		}
	}
}

// StepUpIfStable increases heavy concurrency by at most +1 tier when idle hysteresis,
// resource stability, power, thermal, and throughput conditions are all met.
func (g *Governor) StepUpIfStable(currentThroughput float64) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.nowFn()
	st := g.statusLocked(now)
	if !st.HeavyAllowed {
		g.concurrencyTier = 0
		return 0
	}
	if g.concurrencyTier >= g.cfg.MaxHeavyConcurrency {
		return g.concurrencyTier
	}
	if !g.lastStepUpAt.IsZero() && now.Sub(g.lastStepUpAt) < g.cfg.ResourceStableWindow {
		return g.concurrencyTier
	}
	// If adding concurrency did not improve throughput, step back instead of piling on load.
	if g.concurrencyTier > 0 && g.lastThroughput > 0 && currentThroughput < g.lastThroughput {
		g.concurrencyTier--
		return g.concurrencyTier
	}
	g.concurrencyTier++
	g.lastStepUpAt = now
	g.lastThroughput = currentThroughput
	return g.concurrencyTier
}

// TryAdmit checks foreground protection rules and atomically reserves requestedMiB.
// Control operations are ALWAYS admitted regardless of media playback, pause, or memory pressure.
func (g *Governor) TryAdmit(reservationID string, requestedMiB int, class WorkClass) AdmissionDecision {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.nowFn()
	st := g.statusLocked(now)

	if class == WorkControl {
		return AdmissionDecision{
			Admitted:        true,
			AvailableNewMiB: st.AvailableNewMiB,
			Reason:          "控制指令（暂停/取消/状态/回执）始终优先放行",
		}
	}

	if requestedMiB < 0 {
		requestedMiB = 0
	}

	if class == WorkLight {
		if !st.LightAllowed {
			return AdmissionDecision{
				Admitted:        false,
				AvailableNewMiB: st.AvailableNewMiB,
				Reason:          st.Reason,
			}
		}
		if requestedMiB > 0 && st.AvailableNewMiB < requestedMiB {
			return AdmissionDecision{
				Admitted:        false,
				AvailableNewMiB: st.AvailableNewMiB,
				Reason:          "可用新增内存不足，暂缓轻量任务",
			}
		}
		if reservationID != "" && requestedMiB > 0 {
			g.reservations[reservationID] = requestedMiB
		}
		return AdmissionDecision{
			Admitted:        true,
			AvailableNewMiB: maxInt(0, st.AvailableNewMiB-requestedMiB),
			Reason:          "轻量整理允许执行",
		}
	}

	// Heavy task admission requires ALL gates.
	if !st.HeavyAllowed {
		return AdmissionDecision{
			Admitted:        false,
			AvailableNewMiB: st.AvailableNewMiB,
			Reason:          st.Reason,
		}
	}
	if requestedMiB > st.AvailableNewMiB {
		return AdmissionDecision{
			Admitted:        false,
			AvailableNewMiB: st.AvailableNewMiB,
			Reason:          "可用新增内存低于任务需求（已扣除前台预留与在途预留）",
		}
	}
	if reservationID != "" && requestedMiB > 0 {
		g.reservations[reservationID] = requestedMiB
	}
	return AdmissionDecision{
		Admitted:        true,
		AvailableNewMiB: maxInt(0, st.AvailableNewMiB-requestedMiB),
		Reason:          "空闲稳定且预算充足，已原子预留内存",
	}
}

// Release frees an in-flight memory reservation when a task yields or finishes.
func (g *Governor) Release(reservationID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.reservations, reservationID)
}

// Status computes the current protection snapshot.
func (g *Governor) Status() Status {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.statusLocked(g.nowFn())
}

func (g *Governor) statusLocked(now time.Time) Status {
	if g.manualMode == ManualPause30m && g.manualUntil != nil && now.After(*g.manualUntil) {
		g.manualMode = ManualNone
		g.manualUntil = nil
	}

	inFlight := 0
	for _, v := range g.reservations {
		inFlight += v
	}
	avail := maxInt(0, g.signals.FreeMemMiB-inFlight-g.cfg.ForegroundReserveMiB)
	activities := append([]Activity(nil), g.signals.Activities...)
	if g.nativeAudio && !hasAnyActivity(activities, ActivityMeeting, ActivityMovie, ActivityMusic) {
		activities = append(activities, ActivityMusic)
	}
	if !g.nativeAudio && !g.nativeQuietSince.IsZero() && now.Sub(g.nativeQuietSince) < g.cfg.ResourceStableWindow {
		activities = append(activities, ActivityNewlyStopped)
	}
	eff := strictestActivity(activities)

	st := Status{
		EffectiveActivity:    eff,
		Activities:           activities,
		ManualMode:           g.manualMode,
		ManualUntil:          g.manualUntil,
		TotalMemMiB:          g.cfg.TotalMemMiB,
		FreeMemMiB:           g.signals.FreeMemMiB,
		ForegroundReserveMiB: g.cfg.ForegroundReserveMiB,
		InFlightReservedMiB:  inFlight,
		AvailableNewMiB:      avail,
		OnACPower:            g.signals.OnACPower,
		Thermal:              g.signals.Thermal,
		MemoryPressure:       g.signals.MemoryPressure,
		ConcurrencyTier:      g.concurrencyTier,
		ObservedAt:           now,
	}

	// Hard safety limits always beat manual "away" mode.
	if g.signals.Thermal == ThermalSerious || g.signals.Thermal == ThermalCritical {
		st.Reason = "设备温度偏高，已暂停非必要后台任务"
		return st
	}
	if g.signals.MemoryPressure {
		st.Reason = "系统内存压力告警，已收缩后台并保留前台流畅"
		return st
	}
	if eff == ActivitySleep {
		st.Reason = "日常电脑休眠，本机任务已暂停；唤醒后先对账再恢复"
		return st
	}
	if g.manualMode == ManualPause30m {
		st.Reason = "已手动暂停后台 30 分钟（控制指令仍可用）"
		return st
	}
	if g.manualMode == ManualForegroundFirst {
		st.LightAllowed = true
		st.Reason = "前台优先模式：仅允许轻量整理，暂缓重任务"
		return st
	}

	// Multi-signal strictest protection check.
	hasFeed := containsAct(activities, ActivityFeed)
	hasMusic := containsAct(activities, ActivityMusic)
	hasMovie := containsAct(activities, ActivityMovie)
	hasMeeting := containsAct(activities, ActivityMeeting)

	if hasMeeting {
		st.LightAllowed = false
		st.HeavyAllowed = false
		st.BurstDownloadAllowed = false
		st.Reason = "通话/会议保护：暂缓后台重活、音频播报与突发下载"
		return st
	}
	if hasMovie {
		st.LightAllowed = true
		st.HeavyAllowed = false
		st.BurstDownloadAllowed = false
		st.Reason = "观影保护：暂缓重推理、大模型加载与大文件读写"
		return st
	}
	if hasFeed && hasMusic {
		st.LightAllowed = true
		st.HeavyAllowed = false
		st.BurstDownloadAllowed = false
		st.Reason = "音频与滑动双重保护：保持音频连续并暂停突发下载"
		return st
	}
	if hasFeed {
		st.LightAllowed = true
		st.HeavyAllowed = false
		st.BurstDownloadAllowed = false
		st.Reason = "滑动优先：暂停预取、批处理与突发下载"
		return st
	}
	if hasMusic {
		st.LightAllowed = true
		st.HeavyAllowed = false
		st.BurstDownloadAllowed = false
		st.Reason = "音频保护：仅允许低优先级轻量整理"
		return st
	}
	if eff == ActivityNewlyStopped {
		st.LightAllowed = true
		st.HeavyAllowed = false
		st.BurstDownloadAllowed = false
		st.Reason = "刚停止播放，处于恢复观察期，暂不开新重批次"
		return st
	}
	if eff == ActivityActiveWork && !(g.manualMode == ManualAway && !g.explicitActivities) {
		st.LightAllowed = true
		st.HeavyAllowed = false
		st.BurstDownloadAllowed = true
		st.Reason = "普通交互办公：保留前台响应，仅允许小片段轻量任务"
		return st
	}

	// Idle / Away checks: require AC power and hysteresis unless manual "away" bypasses input idle.
	if !g.signals.OnACPower {
		st.LightAllowed = true
		st.HeavyAllowed = false
		st.BurstDownloadAllowed = false
		st.Reason = "电池供电：暂缓耗时重任务以保障续航"
		return st
	}

	idleElapsed := now.Sub(g.signals.NoInputSince)
	stableElapsed := now.Sub(g.signals.StableSince)
	if g.manualMode != ManualAway && idleElapsed < g.cfg.IdleHysteresis {
		st.LightAllowed = true
		st.HeavyAllowed = false
		st.BurstDownloadAllowed = false
		st.Reason = "无输入观察中（未满稳定阈值），暂不开重任务"
		return st
	}
	if stableElapsed < g.cfg.ResourceStableWindow {
		st.LightAllowed = true
		st.HeavyAllowed = false
		st.BurstDownloadAllowed = false
		st.Reason = "资源稳定观察中，暂不开重任务"
		return st
	}

	st.LightAllowed = true
	st.HeavyAllowed = true
	st.BurstDownloadAllowed = true
	if g.manualMode == ManualAway {
		st.Reason = "我已离开模式：温度与内存正常，允许分批执行重任务"
	} else {
		st.Reason = "接电空闲且资源稳定：允许逐级扩大后台并发"
	}
	return st
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
