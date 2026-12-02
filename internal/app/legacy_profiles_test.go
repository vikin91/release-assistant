package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"release-assistant/internal/dispatch"
	"release-assistant/internal/release"
)

func TestLegacyProfileIgnoresPinningFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	data := `{
	  "version": 1,
	  "active_profile": "legacy",
	  "profiles": [{
	    "id": "legacy",
	    "config": {
	      "Version": "5.0.1",
	      "Branch": "release-5.0",
	      "Components": [
	        {"Name":"fact","Repo":"stackrox/fact","Branch":"release-0.3","Stream":"0.3"},
	        {"Name":"collector","Repo":"stackrox/collector","Branch":"release-3.25","Stream":"3.25"}
	      ],
	      "PinningPR": 123,
	      "ManualPinningPR": 456,
	      "DetectPinningPR": true
	    }
	  }],
	  "pinning_prs": {"5.0.1":{"branch":"release-5.0","number":123}},
	  "releases": {"5.0.1":{"stackrox/stackrox#123":"excluded","stackrox/stackrox#124":"included"}},
	  "component_tags": {"5.0.1":{
	    "fact":{"repo":"stackrox/fact","branch":"release-0.3"},
	    "collector":{"repo":"stackrox/collector","branch":"release-3.25","tag":"3.25.8","sha":"collector-head"}
	  }},
	  "tag_choice_limit": 8
	}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	state, err := OpenReleaseState(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, f, _ := branchPinFixture(t, false)
	s := New(f, f, f, dispatch.New(f, f, f, dispatch.Options{}), nil, Options{Profiles: true, ReleaseState: state})
	profiles, active, warnings := s.ReleaseProfiles()
	if len(profiles) != 1 || active != "legacy" || len(warnings) != 0 {
		t.Fatalf("legacy profile failed to load: %v, %q, %v", profiles, active, warnings)
	}
	refreshAll(t, s)
	x := s.Snapshot()
	excluded := release.Target{Repo: "stackrox/stackrox", PR: 123}
	included := release.Target{Repo: "stackrox/stackrox", PR: 124}
	if x.Choices.PRs[excluded] != release.Excluded || x.Choices.PRs[included] != release.Included ||
		x.Choices.Tags["fact"] != "" || x.Choices.Tags["collector"] != "3.25.8" || x.TagChoiceLimit != 8 {
		t.Fatalf("unrelated saved choices changed: tags=%v PRs=%v limit=%d", x.Choices.Tags, x.Choices.PRs, x.TagChoiceLimit)
	}
	apply(t, s, Action{Kind: "tag-choice-settings", TagChoiceLimit: 9})
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), "PinningPR") || strings.Contains(string(saved), "pinning_prs") {
		t.Fatal("saving settings wrote obsolete pinning choices")
	}
}
