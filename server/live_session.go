package main

import (
	"context"
	"errors"
	"strings"
)

// liveObservationMode controls how a future Live voice/multimodal session
// acquires visual evidence. Continuous streaming screenshots are disallowed by
// default to keep CPU, RAM, and API spending bounded.
type liveObservationMode string

const (
	liveObserveOnDemand     liveObservationMode = "on_demand"
	liveObserveChangeGated  liveObservationMode = "change_gated"
)

// liveSessionConfig defines a provider-neutral configuration for future
// continuous voice / Gemini Live / streaming speech / guide-mode sessions.
type liveSessionConfig struct {
	SessionID            string              `json:"session_id"`
	DeviceID             string              `json:"device_id"`
	Provider             string              `json:"provider"` // e.g. "gemini_live"
	ContinuousVoice      bool                `json:"continuous_voice"`
	StreamingSTT         bool                `json:"streaming_stt"`
	InterruptibleTTS     bool                `json:"interruptible_tts"`
	ObservationMode      liveObservationMode `json:"observation_mode"`
	GuideOverlaysEnabled bool                `json:"guide_overlays_enabled"`
	MaxFPS               int                 `json:"max_fps"`
	MaxInputTokens       int                 `json:"max_input_tokens"`
	MaxTotalTokens       int                 `json:"max_total_tokens"`
}

func (c liveSessionConfig) validate() error {
	if strings.TrimSpace(c.SessionID) == "" || !sessionIDPattern.MatchString(c.SessionID) {
		return errors.New("valid session_id is required")
	}
	if !deviceIDPattern.MatchString(c.DeviceID) {
		return errors.New("valid UUID device_id is required")
	}
	if c.ObservationMode == "" {
		c.ObservationMode = liveObserveOnDemand
	}
	if c.ObservationMode != liveObserveOnDemand && c.ObservationMode != liveObserveChangeGated {
		return errors.New("observation_mode must be on_demand or change_gated")
	}
	if c.MaxFPS < 0 || c.MaxFPS > 2 {
		return errors.New("live session max_fps must be between 0 and 2")
	}
	return nil
}

// liveOverlayHint describes a non-mutating visual guide annotation for future
// Guide Mode rendering inside the Windows client overlay.
type liveOverlayHint struct {
	Label   string `json:"label"`
	X       int    `json:"x"`
	Y       int    `json:"y"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Message string `json:"message,omitempty"`
}

// liveTurnInput carries incremental speech transcripts, interruptions, or
// follow-up commands into the shared orchestrator.
type liveTurnInput struct {
	Transcript     string              `json:"transcript,omitempty"`
	IsFinal        bool                `json:"is_final"`
	InterruptSpeak bool                `json:"interrupt_speak,omitempty"`
	Observation    *unifiedObservation `json:"observation,omitempty"`
}

// liveTurnEvent streams concise spoken responses, overlay hints, and task
// status updates back to the Live client.
type liveTurnEvent struct {
	Kind          string           `json:"kind"` // "speech" | "interrupt" | "task_update" | "overlay" | "error"
	Text          string           `json:"text,omitempty"`
	TaskID        string           `json:"task_id,omitempty"`
	Phase         string           `json:"phase,omitempty"`
	Overlay       *liveOverlayHint `json:"overlay,omitempty"`
	Interruptible bool             `json:"interruptible,omitempty"`
}

// liveSession is the provider-neutral contract that future Gemini Live and
// streaming voice adapters must implement. It reuses the exact same validated
// capability registry and ExperienceAI task orchestrator.
type liveSession interface {
	Config() liveSessionConfig
	Capabilities() []capabilitySpec
	SubmitTurn(ctx context.Context, input liveTurnInput) (string, error)
	Interrupt(ctx context.Context) error
	Close() error
}

// liveSessionHost attaches future Live adapters to the existing bridge
// orchestrator and typed capability registry without duplicating task stores.
type liveSessionHost interface {
	OpenLiveSession(ctx context.Context, cfg liveSessionConfig) (liveSession, error)
	RouteLiveUtterance(deviceID, utterance string) unifiedRouteDecision
	Registry() []capabilitySpec
}

func (b *bridge) RouteLiveUtterance(deviceID, utterance string) unifiedRouteDecision {
	return b.routeRequest(deviceID, utterance)
}

func (b *bridge) Registry() []capabilitySpec {
	return defaultCapabilityRegistry()
}
