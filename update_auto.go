package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	autoUpdateInitialDelay  = 2 * time.Second
	autoUpdateCheckInterval = 30 * time.Minute
	autoUpdateResumeMinGap  = 5 * time.Minute
)

type updateViewState struct {
	Current      string `json:"current"`
	Latest       string `json:"latest"`
	MinVersion   string `json:"minVersion,omitempty"`
	Available    bool   `json:"available"`
	Forced       bool   `json:"forced"`
	Notes        string `json:"notes"`
	ForceMessage string `json:"forceMessage,omitempty"`
	DownloadURL  string `json:"downloadURL,omitempty"`
}

func (d updateDecision) viewState() updateViewState {
	return updateViewState{
		Current:      d.Current,
		Latest:       d.Latest,
		MinVersion:   d.MinVersion,
		Available:    d.Available,
		Forced:       d.Forced,
		Notes:        d.Notes,
		ForceMessage: d.ForceMessage,
		DownloadURL:  d.DownloadURL,
	}
}

type updateCoordinator struct {
	mu             sync.Mutex
	currentVersion string
	fetchManifest  func() (bridgeUpdateManifest, error)
	onState        func(updateViewState)
	logFn          func(string, string)
	nowFn          func() time.Time

	state      updateViewState
	lastCheck  time.Time
	installing bool
	cancel     context.CancelFunc
}

func newUpdateCoordinator(
	currentVersion string,
	fetchManifest func() (bridgeUpdateManifest, error),
	onState func(updateViewState),
	logFn func(string, string),
) *updateCoordinator {
	return &updateCoordinator{
		currentVersion: trimVersionPrefix(currentVersion),
		fetchManifest:  fetchManifest,
		onState:        onState,
		logFn:          logFn,
		nowFn:          time.Now,
		state: updateViewState{
			Current: trimVersionPrefix(currentVersion),
		},
	}
}

func (c *updateCoordinator) State() updateViewState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// CheckOnce fetches the update manifest and updates coordinator state.
// On network or parse error it fails open: existing non-forced usage stays
// unblocked and the error is logged.
func (c *updateCoordinator) CheckOnce() (updateViewState, error) {
	if c.fetchManifest == nil {
		return c.State(), errors.New("未配置更新检查器")
	}
	manifest, err := c.fetchManifest()
	if err != nil {
		if c.logFn != nil {
			c.logFn("update.auto_check_failed", err.Error())
		}
		c.mu.Lock()
		c.lastCheck = c.nowFn()
		st := c.state
		c.mu.Unlock()
		return st, err
	}

	decision := evaluateUpdateDecision(c.currentVersion, manifest)
	st := decision.viewState()
	c.mu.Lock()
	c.state = st
	c.lastCheck = c.nowFn()
	c.mu.Unlock()

	if c.logFn != nil {
		c.logFn("update.evaluated", fmt.Sprintf("current=%s latest=%s min=%s force=%v kind=%s", st.Current, st.Latest, st.MinVersion, st.Forced, decision.Kind))
	}
	if c.onState != nil {
		c.onState(st)
	}
	return st, nil
}

// StartAutoCheck starts non-blocking startup and periodic background checks.
func (c *updateCoordinator) StartAutoCheck(parent context.Context, initialDelay, interval time.Duration) {
	if parent == nil {
		parent = context.Background()
	}
	c.mu.Lock()
	if c.cancel != nil {
		c.cancel()
	}
	ctx, cancel := context.WithCancel(parent)
	c.cancel = cancel
	c.mu.Unlock()

	go func() {
		if initialDelay > 0 {
			timer := time.NewTimer(initialDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		_, _ = c.CheckOnce()

		if interval <= 0 {
			return
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = c.CheckOnce()
			}
		}
	}()
}

func (c *updateCoordinator) StopAutoCheck() {
	c.mu.Lock()
	cancel := c.cancel
	c.cancel = nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// TriggerResumeCheck runs a silent background check if at least minGap has
// elapsed since the last check.
func (c *updateCoordinator) TriggerResumeCheck(minGap time.Duration) bool {
	c.mu.Lock()
	if !c.lastCheck.IsZero() && c.nowFn().Sub(c.lastCheck) < minGap {
		c.mu.Unlock()
		return false
	}
	c.lastCheck = c.nowFn()
	c.mu.Unlock()

	go func() {
		_, _ = c.CheckOnce()
	}()
	return true
}

// CheckLaunchAllowed returns an error if a forced update is currently pending.
func (c *updateCoordinator) CheckLaunchAllowed() error {
	c.mu.Lock()
	st := c.state
	c.mu.Unlock()
	if st.Forced {
		return errors.New(formatForcedUpdateLaunchError(st.Current, st.Latest))
	}
	return nil
}

func (c *updateCoordinator) BeginInstall() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.installing {
		return false
	}
	c.installing = true
	return true
}

func (c *updateCoordinator) EndInstall() {
	c.mu.Lock()
	c.installing = false
	c.mu.Unlock()
}
