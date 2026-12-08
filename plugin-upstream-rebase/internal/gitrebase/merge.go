package gitrebase

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// MergeThreeWay replays the edit that turned base into theirs on top of
// ours, and reports whether that left conflict markers.
//
// It exists so a resolution recorded against one upstream base can be
// carried to another without pasting it wholesale: base is the upstream
// side the edit was originally made against, ours is the upstream side
// now, theirs is the edited result. Pasting theirs directly would revert
// everything upstream changed between base and ours; merging keeps it and
// surfaces the places where the two genuinely disagree.
func MergeThreeWay(base, ours, theirs string) (merged string, conflicted bool, err error) {
	dir, err := os.MkdirTemp("", "rebase-merge-")
	if err != nil {
		return "", false, err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	paths := map[string]string{"ours": ours, "base": base, "theirs": theirs}
	for name, content := range paths {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			return "", false, err
		}
	}
	// git merge-file exits with the number of conflicts it left (capped
	// at 127) and with a negative value - 255 through exec - on error.
	out, err := exec.Command("git", "merge-file", "-p", "--diff3",
		filepath.Join(dir, "ours"), filepath.Join(dir, "base"), filepath.Join(dir, "theirs")).Output()
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() < 1 || ee.ExitCode() > 127 {
			return "", false, fmt.Errorf("git merge-file: %w", err)
		}
		return string(out), true, nil
	}
	return string(out), false, nil
}

// minMeaningfulLine is the trimmed length below which a line is too
// common to carry evidence: blank lines, braces, "})" and friends move
// around in every honest merge.
const minMeaningfulLine = 4

// UpstreamDrop reports lines a proposed resolution removes that only the
// upstream side of the conflict ever had.
type UpstreamDrop struct {
	Path string `json:"path"`
	// Count is how many distinct upstream-only lines the resolution drops.
	Count int `json:"count"`
	// Samples holds the first few, for a message a human can act on.
	Samples []string `json:"samples"`
}

// FindUpstreamDrops reports lines present in the upstream side of a
// conflict (ours) but in neither the merge base nor the fork side
// (theirs), which the resolution does not keep.
//
// Such a line is upstream work the fork never had an opinion about, so
// dropping it is not a resolution of anything - it silently reverts
// upstream. That is the shape of a resolution written against an older
// upstream and replayed here, which is invisible in the result: the file
// compiles, the carry looks applied, and the upstream change is gone.
//
// Comparison is on trimmed lines, so reindenting is not a drop. Returns
// nil when the resolution keeps everything upstream-only.
func FindUpstreamDrops(f ConflictFile, resolved string) *UpstreamDrop {
	if f.Binary || f.Ours == nil {
		return nil
	}
	base, theirs, kept := lineSet(f.Base), lineSet(f.Theirs), lineSet(&resolved)
	drop := &UpstreamDrop{Path: f.Path}
	seen := make(map[string]bool)
	for _, line := range strings.Split(*f.Ours, "\n") {
		t := strings.TrimSpace(line)
		if len(t) < minMeaningfulLine || seen[t] {
			continue
		}
		seen[t] = true
		if base[t] || theirs[t] || kept[t] {
			continue
		}
		drop.Count++
		if len(drop.Samples) < 10 {
			drop.Samples = append(drop.Samples, t)
		}
	}
	if drop.Count == 0 {
		return nil
	}
	return drop
}

func lineSet(s *string) map[string]bool {
	m := make(map[string]bool)
	if s == nil {
		return m
	}
	for _, line := range strings.Split(*s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			m[t] = true
		}
	}
	return m
}
