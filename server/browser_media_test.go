package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestBrowserMediaObservedTitleAndRate(t *testing.T) {
	const objective = "open netflix and select any profile and search for breakin bad and play in 2x"
	for _, scenario := range []string{"success", "wrong rate", "no result", "paused", "wrong query", "already active", "stale", "denied", "replaced", "changed link", "stale twice", "unknown", "late title", "details", "wrong dialog"} {
		t.Run(scenario, func(t *testing.T) {
			b := newBridge(testToken, testAPIToken, nil)
			c := classifyTask(objective, b.visualAICfg)
			if c.SearchQuery != "breakin bad" || c.PlaybackRate != 2 || !c.WantsPlay || c.ProfileName != "any" {
				t.Fatalf("%+v", c)
			}
			var calls []string
			clicks := 0
			b.visualExecutor = func(ctx context.Context, deviceID string, cmd command) (commandReply, bool, error) {
				calls = append(calls, cmd.Operation)
				d := browserReplyData{PageURL: "https://www.netflix.com/browse", PageTitle: "Browse", ObservationID: "choose", DocumentID: "doc"}
				switch cmd.Operation {
				case "list_tabs":
					return commandReply{OK: true, Data: mustMarshal(map[string]any{"tabs": []map[string]any{{"id": 7, "origin": "https://www.netflix.com", "active": true}}})}, true, nil
				case "observe", "wait_for_condition":
					if scenario == "late title" && clicks == 1 && cmd.Operation == "observe" {
						d.PageURL = "https://www.netflix.com/title/1"
						d.PageTitle = "Breaking Bad"
						d.ObservationID = "late-title"
						break
					}
					if len(calls) > 2 {
						d.PageURL = "https://www.netflix.com/search"
						if cmd.Condition == "media_ready" {
							if !validCommand(cmd) || cmd.Target != "Breaking Bad" || clicks != 1 {
								t.Fatal(cmd)
							}
							d.ObservationID = "dialog"
							d.OutcomeSummary = "Playback available for Breaking Bad"
							if scenario == "wrong dialog" {
								d.OutcomeSummary = "Playback available for another title"
							}
							break
						}
						if clicks > 0 {
							d.ObservationID = "refreshed"
							d.ObservedQuery = "breakin bad"
							card := browserElementData{Name: "Breaking Bad", Role: "link", AutomationID: "e7", Enabled: true}
							if scenario == "changed link" {
								card.Link = "https://www.netflix.com/title/other"
							}
							d.Elements = []browserElementData{{Name: "Decoy", Role: "link", AutomationID: "e3", Enabled: true}, card}
						}
						break
					}
					d.Elements = []browserElementData{{Name: "Manage Profiles", Enabled: true, Kind: "profile"}, {Name: "Ada", Enabled: true, Kind: "profile", AutomationID: "e1"}}
					if scenario == "already active" {
						d.ActiveProfile = "Guest"
					}
				case "select_profile":
					if cmd.Target != "Ada" || scenario == "already active" {
						t.Fatalf("profile %s", cmd.Target)
					}
					if scenario == "denied" {
						return commandReply{OK: false, Message: "Profile requires confirmation"}, true, nil
					}
					d.ActiveProfile = "Ada"
				case "search":
					if cmd.Query != "breakin bad" {
						t.Fatal(cmd.Query)
					}
					d.ObservedQuery = cmd.Query
					if scenario == "wrong query" {
						d.ObservedQuery = "different"
					}
					d.PageURL = "https://www.netflix.com/search"
					d.ObservationID = "results"
					d.Elements = []browserElementData{{Name: "Breaking Bad", Region: "chrome", Enabled: true, AutomationID: "e1"}, {Name: "El Camino: A Breaking Bad Movie", Enabled: true, AutomationID: "e2"}}
					if scenario != "no result" {
						d.Elements = append(d.Elements, browserElementData{Name: "Breaking Bad", Enabled: true, AutomationID: "e3", Role: "link"})
					}
				case "click_element":
					clicks++
					if clicks == 2 {
						if cmd.ElementID != "e7" || cmd.ObservationID != "refreshed" || cmd.Target != "Breaking Bad" || scenario != "replaced" && scenario != "stale twice" {
							t.Fatal(cmd)
						}
						if scenario == "stale twice" {
							return commandReply{ErrorCode: "stale_observation"}, true, nil
						}
					} else {
						if cmd.ElementID != "e3" || cmd.ObservationID != "results" || cmd.Target != "Breaking Bad" {
							t.Fatal(cmd)
						}
						if scenario == "unknown" || scenario == "late title" {
							return commandReply{ErrorCode: "action_outcome_unknown"}, true, nil
						}
						if scenario == "replaced" || scenario == "changed link" || scenario == "stale twice" {
							return commandReply{ErrorCode: "stale_observation"}, true, nil
						}
						if scenario == "stale" {
							return commandReply{Message: "stale"}, true, nil
						}
					}
					d.PageURL = "https://www.netflix.com/title/1"
					d.PageTitle = "Breaking Bad"
					if scenario == "details" || scenario == "wrong dialog" {
						d.PageURL = "https://www.netflix.com/search"
						d.PageTitle = "Netflix"
					}
				case "play_media", "set_playback_rate":
					if scenario == "wrong dialog" || scenario == "details" && cmd.Operation == "play_media" && cmd.Query != "Breaking Bad" {
						t.Fatal(cmd)
					}
					if scenario == "denied" || scenario == "wrong query" || scenario == "no result" || scenario == "stale" {
						t.Fatal("played without matching title")
					}
					d.Playback = &browserPlayback{Playing: true, Advancing: true, PlaybackRate: 1}
					if cmd.Operation == "set_playback_rate" {
						if cmd.Rate != 2 {
							t.Fatal(cmd.Rate)
						}
						if scenario != "wrong rate" {
							d.Playback.PlaybackRate = 2
						}
						if scenario == "paused" {
							d.Playback.Advancing = false
						}
					}
				default:
					t.Fatalf("unexpected %s", cmd.Operation)
				}
				return commandReply{OK: true, Data: mustMarshal(d)}, true, nil
			}
			task, _, _ := b.visualTasks.create("owner", testDeviceID, "media", objective, time.Now())
			b.runVisualTask(task)
			st := task.snapshot()
			success := scenario == "success" || scenario == "already active" || scenario == "replaced" || scenario == "details" || scenario == "late title"
			maxCalls := 7
			if scenario == "details" || scenario == "late title" {
				maxCalls = 8
			}
			if scenario == "replaced" {
				maxCalls = 9
			}
			if (st.Status == "completed") != success || st.TokenUsage.TotalTokens != 0 || len(calls) > maxCalls || success && !strings.Contains(st.Reply, "2x") {
				t.Fatalf("status=%s error=%s calls=%v reply=%s", st.Status, st.Error, calls, st.Reply)
			}
			t.Log(calls)
		})
	}
}
func TestBrowserBudgetAndFollowUp(t *testing.T) {
	spoken := classifyTask("Open Netflix select the profile AMIYA search for breaking bad play it into X", defaultVisualAIConfig())
	if spoken.ProfileName != "AMIYA" || spoken.SearchQuery != "breaking bad" || !spoken.WantsPlay || spoken.PlaybackRate != 2 || extractPlaybackRate("look into X") != 0 {
		t.Fatalf("speech parsing: %+v", spoken)
	}
	cfg := defaultAIConfig()
	cfg.maxVisualTotalTokens = 85000
	cfg.maxVisualInputTokens = 80000
	if b := browserBudget(cfg); b.maxTotalTokens != 50000 || b.maxInputTokens != 50000 {
		t.Fatal(b)
	}
	cfg.maxVisualTotalTokens = 1200
	cfg.maxVisualInputTokens = 900
	if b := browserBudget(cfg); b.maxTotalTokens != 1200 || b.maxInputTokens != 900 {
		t.Fatal(b)
	}
	ctx := browserServiceContext{SiteURL: "https://www.netflix.com/", Service: "netflix", UpdatedAt: time.Now()}
	for _, text := range []string{"play Breaking Bad at 2x", "search for Breaking Bad and play in 2x"} {
		c := classifyTaskWithContext(text, defaultVisualAIConfig(), ctx)
		if !c.WantsPlay || c.SearchQuery != "Breaking Bad" || c.PlaybackRate != 2 || c.TargetSite != ctx.SiteURL {
			t.Fatalf("%s: %+v", text, c)
		}
	}
}

func TestBrowserFreshContext(t *testing.T) {
	w := newBrowserWorldState("owner", "browser", "read the title")
	defer w.Release()
	w.UpdateFromReply("observe", browserReplyData{TabID: 1, ObservationID: "a", PageURL: "https://example.test/watch", ActiveProfile: "Ada", ObservedQuery: "movie", Elements: []browserElementData{{Name: "Play", Enabled: true, AutomationID: "e1"}}, Playback: &browserPlayback{Playing: true, Advancing: true}}, time.Now())
	w.UpdateFromReply("switch_tab", browserReplyData{TabID: 2, PageURL: "https://other.test/home"}, time.Now())
	if w.ActiveProfile != "" || w.ObservedQuery != "" || w.LastPlayback != nil || len(w.Controls) > 0 || w.ObservationID != "" {
		t.Fatal("cross-tab evidence retained")
	}
}

func TestDirectBrowserRouting(t *testing.T) {
	for _, tc := range []struct{ phrase, profile string }{
		{"first profile from the left", "leftmost"}, {"profile AMIYA", "AMIYA"},
	} {
		c := classifyTask("Open Netflix, select the "+tc.phrase+", search for Breaking Bad and play it at 2x.", defaultVisualAIConfig())
		if c.Kind != taskKindComplexBrowser || c.ProfileName != tc.profile || c.SearchQuery != "Breaking Bad" || !c.WantsPlay || c.PlaybackRate != 2 {
			t.Fatalf("%+v", c)
		}
	}
	for _, tc := range []struct{ phrase, target string }{
		{"click on this", "this"}, {"click on the Reports button on this page", "Reports"}, {"click on Dashboard", "Dashboard"},
	} {
		c := classifyTaskWithContext(tc.phrase, defaultVisualAIConfig(), browserServiceContext{SiteURL: "https://example.test/"})
		if !c.HasNativeCall || c.NativeCall.Name != "browser_dom_action" || string(c.NativeCall.Args["target"]) != "\""+tc.target+"\"" || string(c.NativeCall.Args["operation"]) != "\"click_element\"" {
			t.Fatalf("%s: %+v", tc.phrase, c)
		}
	}
}
