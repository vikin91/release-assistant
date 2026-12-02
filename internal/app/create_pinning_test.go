package app

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"release-assistant/internal/dispatch"
	"release-assistant/internal/release"
)

type createPinningFixture struct {
	*fixture
	live   release.Pins
	writes []release.PinningRequest
	err    error
}

func (f *createPinningFixture) ReadBranchPins(context.Context, string, string) (release.Pins, error) {
	return f.live, nil
}

func (f *createPinningFixture) OpenPinningPR(_ context.Context, req release.PinningRequest) (int, error) {
	f.writes = append(f.writes, req)
	if f.err != nil {
		return 0, f.err
	}
	return 42, nil
}

func TestCreatePinningPR(t *testing.T) {
	for name, tc := range map[string]struct {
		readOnly, scanner, noChange, stalePreview, stalePins, failedPins, movedHead, changedFile, staleTag bool
		wantBlock                                                                                          string
		writerFails                                                                                        bool
	}{
		"opens a 5.0 PR before component images exist": {},
		"opens a 4.11 PR with a scanner change":        {scanner: true},
		"blocks writes in read-only mode":              {readOnly: true, wantBlock: "--enable-writes"},
		"blocks PRs without changes":                   {noChange: true, wantBlock: "already match"},
		"blocks an unverified tag":                     {staleTag: true, wantBlock: "verified Fact tag"},
		"rejects a stale preview":                      {stalePreview: true, wantBlock: "proposed pins changed"},
		"waits for current branch pins":                {stalePins: true, wantBlock: "Loading version files from the ACS release branch…"},
		"reports a failed branch pin read":             {failedPins: true, wantBlock: "Could not verify the current ACS branch pins."},
		"rejects a moved release head at dispatch":     {movedHead: true, wantBlock: "branch pins changed"},
		"rejects changed file contents at dispatch":    {changedFile: true, wantBlock: "reviewed contents of FACT_VERSION changed"},
		"logs GitHub request ID at error level":        {writerFails: true},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := configuration()
			_, fixture := newFixture()
			f := &createPinningFixture{fixture: fixture}
			const requestID = "GitHub request ID A012:BC34"
			var logOutput strings.Builder
			if tc.writerFails {
				f.err = errors.New("gh: Not Found (HTTP 404) (" + requestID + ")")
			}
			if tc.scanner {
				cfg.Version, cfg.Branch = "4.11.1", "release-4.11"
				cfg.Components = append(cfg.Components, release.Source{Name: "scanner", Repo: "stackrox/scanner", Branch: "release-2.40", Stream: "2.40"})
			}
			statePath := filepath.Join(t.TempDir(), "state.json")
			open := func() *ReleaseState {
				t.Helper()
				state, err := OpenReleaseState(statePath, nil)
				if err != nil {
					t.Fatal(err)
				}
				return state
			}
			state := open()
			if err := state.SetInitialRelease(cfg); err != nil {
				t.Fatal(err)
			}
			makeSession := func(state *ReleaseState) *Session {
				dispatcher := dispatch.New(f, f, f, dispatch.Options{EnableWrites: !tc.readOnly, PinningWriter: f})
				return New(f, f, f, dispatcher, NewLog(&logOutput, false), Options{Profiles: true, ReleaseState: state})
			}
			readChoices := func() []byte {
				t.Helper()
				data, err := os.ReadFile(statePath)
				if err != nil {
					t.Fatal(err)
				}
				return data
			}
			choices := readChoices()
			s := makeSession(state)
			acs := f.repos["acs"]
			acs.Source = cfg.ACS()
			acs.Pins.Contents = map[string]string{"fact": "0.3.76\n", "collector": "3.25.7\n"}
			s.choices.Tags = map[string]string{"fact": "0.3.77", "collector": "3.25.7"}
			if tc.noChange {
				s.choices.Tags["fact"] = "0.3.76"
			}
			if tc.scanner {
				s.choices.Tags["scanner"] = "2.40.2"
				acs.Pins.Contents["scanner"], acs.Pins.Versions["scanner"] = "2.40.1\n", "2.40.1"
			}
			f.live = acs.Pins
			f.live.Contents = maps.Clone(acs.Pins.Contents)
			if tc.movedHead {
				f.live.Head = "moved"
			}
			if tc.changedFile {
				f.live.Contents["fact"] = "0.3.75\n"
			}
			if tc.stalePins {
				acs.Pins.Evidence.Historical = true
			}
			if tc.failedPins {
				acs.Pins.Evidence.Error = "version file unavailable"
			}
			s.repos["acs"] = acs
			for _, source := range cfg.Components {
				evidence := observed()
				evidence.Historical = tc.staleTag && source.Name == "fact"
				s.repos[source.Name] = release.Repository{Source: source, Head: "component-head", Evidence: observed(),
					Tags: []release.Tag{{Name: s.choices.Tags[source.Name], SHA: "component-tag", Belongs: release.Yes, Evidence: evidence}}}
			}
			p := s.Snapshot().PinningPreview
			if tc.readOnly || tc.noChange || tc.stalePins || tc.failedPins || tc.staleTag {
				if !strings.Contains(strings.Join(p.Reasons, " "), tc.wantBlock) {
					t.Fatalf("blockers = %v", p.Reasons)
				}
			} else if len(p.Reasons) > 0 {
				t.Fatalf("unexpected blockers: %+v", p)
			}
			if tc.stalePreview {
				p.ID = "earlier-preview"
			}
			err := s.Apply(t.Context(), Action{Kind: "create-pinning-pr", ID: p.ID, Generation: s.generation, ProfileID: s.activeProfile})
			if tc.wantBlock != "" {
				if err == nil || len(f.writes) != 0 {
					t.Fatalf("err=%v writes=%v", err, f.writes)
				}
				if tc.movedHead || tc.changedFile || tc.stalePreview {
					if !strings.Contains(err.Error(), tc.wantBlock) {
						t.Fatalf("err=%v, want %q", err, tc.wantBlock)
					}
				}
				if tc.readOnly {
					ctx := s.dispatcher.WithScope(t.Context())
					if _, err := s.dispatcher.CreatePinningPR(ctx, p.Request, func() bool { return true }); err == nil || len(f.writes) != 0 {
						t.Fatal("read-only dispatch admitted the writer")
					}
				}
				return
			}
			if tc.writerFails {
				if !errors.Is(err, f.err) || len(f.writes) != 1 {
					t.Fatalf("err=%v writes=%v", err, f.writes)
				}
				if !slices.ContainsFunc(s.Snapshot().LogEntries, func(r Record) bool {
					return r.Level() == "Error" && strings.Contains(r.Message(), requestID)
				}) || !strings.Contains(logOutput.String(), "Error: [5.0.1] "+f.err.Error()) {
					t.Fatalf("request ID missing from the error log: %s", logOutput.String())
				}
				return
			}
			if err != nil || len(f.writes) != 1 {
				t.Fatalf("err=%v writes=%v", err, f.writes)
			}
			want := []release.PinChange{{Path: "FACT_VERSION", Before: "0.3.76\n", After: "0.3.77\n"}}
			if tc.scanner {
				want = append(want, release.PinChange{Path: "SCANNER_VERSION", Before: "2.40.1\n", After: "2.40.2\n"})
			}
			if !slices.Equal(f.writes[0].Changes, want) {
				t.Fatalf("wrong files: %+v", f.writes[0].Changes)
			}
			if _, err := s.dispatcher.CreatePinningPR(t.Context(), p.Request, func() bool { return true }); err == nil || len(f.writes) != 1 {
				t.Fatal("unscoped dispatch admitted the writer")
			}
			x := s.Snapshot()
			if receipt := x.CreatedPinningPR; receipt.Number != 42 || receipt.URL != "https://github.com/stackrox/stackrox/pull/42" ||
				len(x.Choices.PRs) != 0 {
				t.Fatalf("creation failed to acknowledge PR without including it: %+v", receipt)
			}
			if !x.PinningPreview.Created || !x.PRListRefreshes["acs"].Pending || x.PinningPRSearch.Checked {
				t.Fatal("creation should request an ordinary ACS refresh without starting a pinning search")
			}
			s.flushDashboards()
			if !bytes.Equal(choices, readChoices()) {
				t.Fatal("creation changed state.json")
			}
			restored := makeSession(open()).Snapshot()
			if restored.CreatedPinningPR.Number != 0 || len(restored.PinningPreview.Reasons) == 0 {
				t.Fatalf("restored receipt or authorization was wrong: %+v", restored.CreatedPinningPR)
			}
			apply(t, s, Action{Kind: "clear-tag", Component: "fact"})
			if s.Snapshot().PinningPreview.Created {
				t.Fatal("creation receipt applied to a different tag selection")
			}
		})
	}
}
