package gitrebase

import (
	"strings"
	"testing"
)

func strptr(s string) *string { return &s }

func TestMergeThreeWayPortsEditOntoNewUpstream(t *testing.T) {
	// base: the upstream side an edit was once made against.
	// ours: upstream now - it grew a line the edit never saw.
	// theirs: the edited result, recorded against base.
	// The two sides touch opposite ends of the file, so this is the
	// everyday case: upstream grew something the edit never saw.
	base := "package p\n\nfunc A() {}\n\nfunc B() {}\n\nfunc C() {}\n"
	ours := "package p\n\nfunc Added() {}\n\nfunc A() {}\n\nfunc B() {}\n\nfunc C() {}\n"
	theirs := "package p\n\nfunc A() {}\n\nfunc B() {}\n\nfunc C() {}\n\nfunc Carry() {}\n"

	merged, conflicted, err := MergeThreeWay(base, ours, theirs)
	if err != nil {
		t.Fatalf("MergeThreeWay: %v", err)
	}
	if conflicted {
		t.Fatalf("expected a clean merge, got conflicts:\n%s", merged)
	}
	for _, want := range []string{"func Added() {}", "func Carry() {}"} {
		if !strings.Contains(merged, want) {
			t.Errorf("merged result lost %q:\n%s", want, merged)
		}
	}
}

func TestMergeThreeWayReportsConflict(t *testing.T) {
	base := "one\ntwo\nthree\n"
	ours := "one\nUPSTREAM\nthree\n"
	theirs := "one\nFORK\nthree\n"

	merged, conflicted, err := MergeThreeWay(base, ours, theirs)
	if err != nil {
		t.Fatalf("MergeThreeWay: %v", err)
	}
	if !conflicted {
		t.Fatalf("expected a conflict, got:\n%s", merged)
	}
	if !strings.Contains(merged, "<<<<<<<") {
		t.Errorf("conflicted merge should carry markers:\n%s", merged)
	}
}

func TestFindUpstreamDrops(t *testing.T) {
	// The real shape of the bug: a resolution recorded against an older
	// upstream, replayed here. It keeps the carry but drops the function
	// upstream added in the meantime.
	f := ConflictFile{
		Path:   "cmd/controllermanager.go",
		Base:   strptr("func Run() {\n\tstart()\n}\n"),
		Ours:   strptr("func Run() {\n\trecoveryEnabled := leaderElectionRecoveryEnabled(logger)\n\tstart()\n}\n"),
		Theirs: strptr("func Run() {\n\tstart()\n\topenshiftPatch()\n}\n"),
	}
	resolved := "func Run() {\n\tstart()\n\topenshiftPatch()\n}\n"

	drop := FindUpstreamDrops(f, resolved)
	if drop == nil {
		t.Fatal("expected the dropped upstream line to be reported")
	}
	if drop.Count != 1 || drop.Samples[0] != "recoveryEnabled := leaderElectionRecoveryEnabled(logger)" {
		t.Errorf("unexpected drop: %+v", drop)
	}
}

func TestFindUpstreamDropsAllowsHonestResolutions(t *testing.T) {
	f := ConflictFile{
		Path:   "f.go",
		Base:   strptr("a := 1\nb := 2\n"),
		Ours:   strptr("a := 1\nb := 2\nupstreamLine := 3\n"),
		Theirs: strptr("a := 1\nforkLine := 9\n"),
	}
	// Keeps the upstream line and the fork line: a real merge.
	if drop := FindUpstreamDrops(f, "a := 1\nforkLine := 9\nupstreamLine := 3\n"); drop != nil {
		t.Errorf("clean merge flagged as a drop: %+v", drop)
	}
	// Dropping a line the fork side also lacks is fine when the base had
	// it: that is the fork deliberately removing pre-existing code.
	g := ConflictFile{
		Path:   "f.go",
		Base:   strptr("a := 1\nsharedLine := 2\n"),
		Ours:   strptr("a := 1\nsharedLine := 2\nupstreamLine := 3\n"),
		Theirs: strptr("a := 1\n"),
	}
	if drop := FindUpstreamDrops(g, "a := 1\nupstreamLine := 3\n"); drop != nil {
		t.Errorf("fork removing base code flagged as a drop: %+v", drop)
	}
}

func TestFindUpstreamDropsIgnoresReindentAndNoise(t *testing.T) {
	f := ConflictFile{
		Path:   "f.go",
		Base:   strptr("x\n"),
		Ours:   strptr("x\n\t\tdeeplyIndentedCall()\n\t}\n\n"),
		Theirs: strptr("x\n"),
	}
	// Same line, different indentation, plus a stray brace: not drops.
	if drop := FindUpstreamDrops(f, "x\ndeeplyIndentedCall()\n"); drop != nil {
		t.Errorf("reindent or brace flagged as a drop: %+v", drop)
	}
}

func TestFindUpstreamDropsSkipsBinary(t *testing.T) {
	f := ConflictFile{Path: "f.bin", Binary: true, Ours: strptr("whatever")}
	if drop := FindUpstreamDrops(f, ""); drop != nil {
		t.Errorf("binary file should not be scanned: %+v", drop)
	}
}
