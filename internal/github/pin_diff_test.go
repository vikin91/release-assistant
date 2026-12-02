package github

import (
	"strings"
	"testing"

	"release-assistant/internal/release"
)

const factPinDiff = `diff --git a/FACT_VERSION b/FACT_VERSION
index abcdef1..1234567 100644
--- a/FACT_VERSION
+++ b/FACT_VERSION
@@ -1 +1 @@
-0.3.76
+0.3.77
`

func TestExactPinDiffComparesFormattingAndMode(t *testing.T) {
	want := release.PinSignature([]release.PinChange{{Path: "FACT_VERSION", Before: "0.3.76\n", After: "0.3.77\n"}})
	for name, diff := range map[string]string{
		"same":             factPinDiff,
		"mode change":      strings.ReplaceAll(factPinDiff, "index abcdef1..1234567 100644", "old mode 100644\nnew mode 100755\nindex abcdef1..1234567"),
		"no final newline": factPinDiff + "\\ No newline at end of file\n",
		"extra file":       factPinDiff + strings.ReplaceAll(factPinDiff, "FACT_VERSION", "COLLECTOR_VERSION"),
	} {
		t.Run(name, func(t *testing.T) {
			if (exactPinDiff(diff, map[string]bool{"FACT_VERSION": true}) == want) != (name == "same") {
				t.Fatalf("wrong comparison for %q", diff)
			}
		})
	}
}
