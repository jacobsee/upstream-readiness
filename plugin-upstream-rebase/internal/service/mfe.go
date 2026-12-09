package service

// MFE-backing actions. The plugin's own UI (step-runtime, resolution,
// workflow-step-config slots) calls these through pluginApi.execute with
// workflow_id / step_id / workflow_run_id scoping lifted into the
// ExecuteRequest envelope; storage is the plugin's own Postgres.
//
// These same actions are the seam a future AI resolver plugs into: it
// reads conflict_get and writes resolution_save / decisions_save (with
// resolved_by "ai:<model>") exactly as a human does through the UI.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jacobsee/upstream-readiness/plugin-upstream-rebase/internal/gitrebase"
	"github.com/jacobsee/upstream-readiness/plugin-upstream-rebase/internal/store"
	"github.com/jacobsee/upstream-readiness/pluginkit/execstream"
	"github.com/jacobsee/upstream-readiness/pluginkit/patchqueue"
	pluginpb "github.com/jacobsee/upstream-readiness/proto/gen/pluginsdk/v1"
)

// Conflict markers at the start of a line, as git writes them.
var (
	conflictStart = regexp.MustCompile(`(?m)^<{7}( |$)`)
	conflictEnd   = regexp.MustCompile(`(?m)^>{7}( |$)`)
)

func decodePayload(req *pluginpb.ExecuteRequest, v any) error {
	if raw := req.GetPayload(); len(raw) > 0 {
		if err := json.Unmarshal(raw, v); err != nil {
			return fmt.Errorf("decode payload: %w", err)
		}
	}
	return nil
}

func (s *Rebaser) requireStep(req *pluginpb.ExecuteRequest) (workflowID, stepID string, err error) {
	if s.Store == nil {
		return "", "", errors.New("plugin store is not configured; set --pg-dsn or PG_DSN")
	}
	if !patchqueue.InWorkflow(req) {
		return "", "", errors.New("workflow_id and step_id are required; open this from a workflow")
	}
	return req.GetWorkflowId(), req.GetStepId(), nil
}

// run_get: the commit table and run state. Scoped by workflow_run_id +
// step_id (the step-runtime and resolution slots pass runId).
func (s *Rebaser) handleRunGet(ctx context.Context, req *pluginpb.ExecuteRequest, stream pluginpb.Plugin_ExecuteServer) error {
	wf, st, err := s.requireStep(req)
	if err != nil {
		return err
	}
	runID := req.GetWorkflowRunId()
	if runID == "" || runID == "ad-hoc" {
		return errors.New("workflow_run_id is required")
	}
	run, err := s.Store.GetRun(ctx, runID, st)
	if err != nil {
		return err
	}
	if run == nil {
		return execstream.SendFinalJSON(stream, map[string]any{"run": nil, "commits": []store.CommitRow{}})
	}
	commits, err := s.Store.ListCommits(ctx, runID, st)
	if err != nil {
		return err
	}
	openConflict, err := s.Store.OpenConflictID(ctx, runID, st)
	if err != nil {
		return err
	}
	decisions, err := s.Store.ListDecisions(ctx, wf, st)
	if err != nil {
		return err
	}
	byKey := map[string]store.Decision{}
	for _, d := range decisions {
		byKey[decisionKey(d.OrigSHA, d.Question)] = d
	}
	// Rows awaiting a decision, with the question each one asks and any
	// answer already saved (so the form can pre-fill).
	type pendingDecision struct {
		store.CommitRow
		Question string          `json:"question"`
		Saved    *store.Decision `json:"saved,omitempty"`
	}
	pending := []pendingDecision{}
	for _, c := range commits {
		if c.Status != stAwaitingDecision {
			continue
		}
		q := qClassify
		if !gitrebase.NeedsClassification(gitrebase.Kind(c.Kind)) {
			q = qEmpty
		}
		pd := pendingDecision{CommitRow: c, Question: q}
		if d, ok := byKey[decisionKey(c.OrigSHA, q)]; ok {
			pd.Saved = &d
		}
		pending = append(pending, pd)
	}
	return execstream.SendFinalJSON(stream, map[string]any{
		"run":              run,
		"commits":          commits,
		"open_conflict_id": openConflict,
		"pending":          pending,
	})
}

// conflict_get: every side of every conflicted file, the commit, the
// saved resolution for this exact fingerprint (if one exists yet), and
// earlier resolutions of the same commit subject as hints.
func (s *Rebaser) handleConflictGet(ctx context.Context, req *pluginpb.ExecuteRequest, stream pluginpb.Plugin_ExecuteServer) error {
	var body struct {
		ConflictID string `json:"conflict_id"`
	}
	if err := decodePayload(req, &body); err != nil {
		return err
	}
	if s.Store == nil {
		return errors.New("plugin store is not configured")
	}
	c, err := s.Store.GetConflict(ctx, body.ConflictID)
	if err != nil {
		return err
	}
	if c == nil {
		return fmt.Errorf("unknown conflict %q", body.ConflictID)
	}
	saved, err := s.Store.FindResolution(ctx, c.WorkflowID, c.StepID, c.Fingerprint)
	if err != nil {
		return err
	}
	hints, err := s.Store.ListResolutions(ctx, c.WorkflowID, c.StepID, c.Subject)
	if err != nil {
		return err
	}
	prepared, err := s.prepareHints(ctx, c, hints)
	if err != nil {
		return err
	}
	return execstream.SendFinalJSON(stream, map[string]any{
		"conflict": c,
		"saved":    saved,
		"hints":    prepared,
	})
}

// hintFile is one path of an earlier resolution, prepared for reuse
// against the conflict in hand.
type hintFile struct {
	Content *string `json:"content,omitempty"`
	Deleted bool    `json:"deleted,omitempty"`
	Take    string  `json:"take,omitempty"`
	// Stale reports that upstream's side of this path has moved since the
	// hint was recorded, so taking Content verbatim would revert whatever
	// upstream did in the meantime.
	Stale bool `json:"stale"`
	// Merged is Content ported onto the current upstream side with a
	// three-way merge. Present only when Stale and the port was possible;
	// MergeConflicts says it still carries markers for a human to finish.
	Merged         *string `json:"merged,omitempty"`
	MergeConflicts bool    `json:"merge_conflicts,omitempty"`
}

type hintOut struct {
	ResolutionID string              `json:"resolution_id"`
	Subject      string              `json:"subject"`
	Kind         string              `json:"kind"`
	ResolvedBy   string              `json:"resolved_by"`
	CreatedInRun string              `json:"created_in_run"`
	UpdatedAt    time.Time           `json:"updated_at"`
	UseCount     int                 `json:"use_count"`
	Files        map[string]hintFile `json:"files"`
	// StalePaths lists the paths of Files whose upstream side moved.
	StalePaths []string `json:"stale_paths,omitempty"`
}

// prepareHints turns earlier resolutions of the same commit into reuse
// candidates for this conflict.
//
// A resolution is a whole-file answer to one specific question: these
// three sides, this upstream. Replaying it against a different upstream
// silently reverts everything upstream changed in that file, which is
// invisible in the result. So each hint is compared against the upstream
// side it was recorded with, and where that has moved the hint is marked
// stale and carries a three-way merge onto the current upstream instead
// of inviting a verbatim paste.
func (s *Rebaser) prepareHints(ctx context.Context, c *store.Conflict, hints []store.Resolution) ([]hintOut, error) {
	var current []gitrebase.ConflictFile
	if err := json.Unmarshal(c.Files, &current); err != nil {
		return nil, fmt.Errorf("decode conflict files: %w", err)
	}
	ours := make(map[string]*string, len(current))
	for _, f := range current {
		if !f.Binary {
			ours[f.Path] = f.Ours
		}
	}

	out := []hintOut{}
	for _, h := range hints {
		if h.Fingerprint == c.Fingerprint || h.Kind != "files" {
			continue
		}
		var files map[string]gitrebase.FileResolution
		if err := json.Unmarshal(h.Files, &files); err != nil {
			continue // a hint we can't read is a hint we don't offer
		}
		// The conflict this hint answered, for the upstream side it saw.
		recorded := map[string]*string{}
		if hc, err := s.Store.ConflictByFingerprint(ctx, h.WorkflowID, h.StepID, h.Fingerprint); err != nil {
			return nil, err
		} else if hc != nil {
			var hcFiles []gitrebase.ConflictFile
			if err := json.Unmarshal(hc.Files, &hcFiles); err == nil {
				for _, f := range hcFiles {
					recorded[f.Path] = f.Ours
				}
			}
		}

		prepared := hintOut{
			ResolutionID: h.ResolutionID, Subject: h.Subject, Kind: h.Kind, ResolvedBy: h.ResolvedBy,
			CreatedInRun: h.CreatedInRun, UpdatedAt: h.UpdatedAt, UseCount: h.UseCount,
			Files: map[string]hintFile{},
		}
		for path, fr := range files {
			curOurs, inConflict := ours[path]
			if !inConflict {
				continue // not a path we're being asked about now
			}
			hf := hintFile{Content: fr.Content, Deleted: fr.Deleted, Take: fr.Take}
			was := recorded[path]
			// No record of what it was written against, or upstream has
			// moved: either way this content cannot be trusted verbatim.
			hf.Stale = was == nil || curOurs == nil || *was != *curOurs
			if hf.Stale && fr.Content != nil && was != nil && curOurs != nil {
				// A hint that won't port is a hint we don't offer; it must
				// not take the whole conflict panel down with it.
				if merged, conflicted, err := gitrebase.MergeThreeWay(*was, *curOurs, *fr.Content); err == nil {
					hf.Merged, hf.MergeConflicts = &merged, conflicted
				}
			}
			if hf.Stale {
				prepared.StalePaths = append(prepared.StalePaths, path)
			}
			prepared.Files[path] = hf
		}
		if len(prepared.Files) == 0 {
			continue
		}
		sort.Strings(prepared.StalePaths)
		out = append(out, prepared)
	}
	return out, nil
}

// resolution_save: answer a conflict. kind "files" must cover every
// conflicted path; kind "skip" drops the commit and needs a reason.
func (s *Rebaser) handleResolutionSave(ctx context.Context, req *pluginpb.ExecuteRequest, stream pluginpb.Plugin_ExecuteServer) error {
	var body struct {
		ConflictID string                              `json:"conflict_id"`
		Kind       string                              `json:"kind"`
		Files      map[string]gitrebase.FileResolution `json:"files"`
		Reason     string                              `json:"reason"`
		ResolvedBy string                              `json:"resolved_by"`
		// AllowUpstreamDrops confirms that dropping upstream-only lines
		// is deliberate. Without it such a resolution is refused.
		AllowUpstreamDrops bool `json:"allow_upstream_drops"`
	}
	if err := decodePayload(req, &body); err != nil {
		return err
	}
	if s.Store == nil {
		return errors.New("plugin store is not configured")
	}
	c, err := s.Store.GetConflict(ctx, body.ConflictID)
	if err != nil {
		return err
	}
	if c == nil {
		return fmt.Errorf("unknown conflict %q", body.ConflictID)
	}
	var conflictFiles []gitrebase.ConflictFile
	if err := json.Unmarshal(c.Files, &conflictFiles); err != nil {
		return fmt.Errorf("decode conflict files: %w", err)
	}
	if body.Kind == "skip" {
		body.Files = nil
	}
	drops, err := checkAnswer(body.Kind, body.Files, body.Reason, conflictPaths(conflictFiles), conflictFiles, body.AllowUpstreamDrops)
	if err != nil {
		return err
	}
	if len(drops) > 0 {
		return sendDropsRejection(stream, drops)
	}
	files, err := json.Marshal(body.Files)
	if err != nil {
		return err
	}
	if body.ResolvedBy == "" {
		body.ResolvedBy = "human"
	}
	saved, err := s.Store.UpsertResolution(ctx, store.Resolution{
		WorkflowID: c.WorkflowID, StepID: c.StepID, Fingerprint: c.Fingerprint, Subject: c.Subject, OrigSHA: c.OrigSHA,
		Kind: body.Kind, Files: files, Reason: body.Reason, ResolvedBy: body.ResolvedBy, CreatedInRun: c.WorkflowRunID,
	})
	if err != nil {
		return err
	}
	return execstream.SendFinalJSON(stream, map[string]any{"resolution": saved})
}

func conflictPaths(files []gitrebase.ConflictFile) []string {
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.Path
	}
	return paths
}

// checkAnswer validates an answer to a conflict. kind "skip" needs a
// reason; kind "files" must cover every path in paths, with no markers
// left in. sides, when the conflict is known, adds the checks that need
// its content: no text content for a binary file, and no silent revert
// of upstream-only lines unless allowDrops. Drops are returned rather
// than failed so the caller can ask the human to confirm them.
func checkAnswer(kind string, files map[string]gitrebase.FileResolution, reason string, paths []string,
	sides []gitrebase.ConflictFile, allowDrops bool) ([]gitrebase.UpstreamDrop, error) {
	switch kind {
	case "skip":
		if strings.TrimSpace(reason) == "" {
			return nil, errors.New("a reason is required to skip a commit")
		}
		return nil, nil
	case "files":
	default:
		return nil, errors.New(`kind must be "files" or "skip"`)
	}
	var missing []string
	for _, p := range paths {
		fr, ok := files[p]
		if !ok {
			missing = append(missing, p)
			continue
		}
		if fr.Content == nil && !fr.Deleted && fr.Take != "ours" && fr.Take != "theirs" {
			return nil, fmt.Errorf("resolution for %s must set content, deleted, or take=ours|theirs", p)
		}
		if fr.Content != nil && conflictStart.MatchString(*fr.Content) && conflictEnd.MatchString(*fr.Content) {
			return nil, fmt.Errorf("%s still contains conflict markers", p)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("resolution must cover every conflicted path; missing: %s", strings.Join(missing, ", "))
	}
	for _, f := range sides {
		if f.Binary && files[f.Path].Content != nil {
			return nil, fmt.Errorf("%s is binary: choose ours, theirs, or delete", f.Path)
		}
	}
	// A resolution that removes lines only the upstream side had is not
	// resolving a conflict, it is reverting upstream - the signature of
	// an answer written against an older base. Refuse it unless the
	// human says it is intended.
	if allowDrops {
		return nil, nil
	}
	var drops []gitrebase.UpstreamDrop
	for _, f := range sides {
		fr := files[f.Path]
		if fr.Content == nil {
			continue // take=ours|theirs and delete are explicit choices
		}
		if d := gitrebase.FindUpstreamDrops(f, *fr.Content); d != nil {
			drops = append(drops, *d)
		}
	}
	return drops, nil
}

func sendDropsRejection(stream pluginpb.Plugin_ExecuteServer, drops []gitrebase.UpstreamDrop) error {
	return execstream.SendFinalJSON(stream, map[string]any{
		"rejected":       "upstream_drops",
		"upstream_drops": drops,
	})
}

// resolution_get: one saved resolution with the conflict it answered
// (the most recent capture of its fingerprint), so the answer can be
// edited against every side of every file. conflict is null once run
// history holding it has been wiped.
func (s *Rebaser) handleResolutionGet(ctx context.Context, req *pluginpb.ExecuteRequest, stream pluginpb.Plugin_ExecuteServer) error {
	wf, st, err := s.requireStep(req)
	if err != nil {
		return err
	}
	var body struct {
		ResolutionID string `json:"resolution_id"`
	}
	if err := decodePayload(req, &body); err != nil {
		return err
	}
	res, err := s.Store.GetResolution(ctx, wf, st, body.ResolutionID)
	if err != nil {
		return err
	}
	if res == nil {
		return fmt.Errorf("unknown resolution %q", body.ResolutionID)
	}
	c, err := s.Store.ConflictByFingerprint(ctx, wf, st, res.Fingerprint)
	if err != nil {
		return err
	}
	return execstream.SendFinalJSON(stream, map[string]any{"resolution": res, "conflict": c})
}

// resolution_revise: replace the answer of a saved resolution in place.
// The same checks as resolution_save apply, against the conflict it
// answered. When that conflict is no longer stored, the answer must
// still cover the paths it covered before, and the upstream-drop check
// cannot run (the response says so in "unchecked").
func (s *Rebaser) handleResolutionRevise(ctx context.Context, req *pluginpb.ExecuteRequest, stream pluginpb.Plugin_ExecuteServer) error {
	wf, st, err := s.requireStep(req)
	if err != nil {
		return err
	}
	var body struct {
		ResolutionID       string                              `json:"resolution_id"`
		Kind               string                              `json:"kind"`
		Files              map[string]gitrebase.FileResolution `json:"files"`
		Reason             string                              `json:"reason"`
		ResolvedBy         string                              `json:"resolved_by"`
		AllowUpstreamDrops bool                                `json:"allow_upstream_drops"`
	}
	if err := decodePayload(req, &body); err != nil {
		return err
	}
	res, err := s.Store.GetResolution(ctx, wf, st, body.ResolutionID)
	if err != nil {
		return err
	}
	if res == nil {
		return fmt.Errorf("unknown resolution %q", body.ResolutionID)
	}
	c, err := s.Store.ConflictByFingerprint(ctx, wf, st, res.Fingerprint)
	if err != nil {
		return err
	}
	var sides []gitrebase.ConflictFile
	var paths []string
	if c != nil {
		if err := json.Unmarshal(c.Files, &sides); err != nil {
			return fmt.Errorf("decode conflict files: %w", err)
		}
		paths = conflictPaths(sides)
	} else if body.Kind == "files" {
		var old map[string]gitrebase.FileResolution
		if err := json.Unmarshal(res.Files, &old); err != nil {
			return fmt.Errorf("decode resolution files: %w", err)
		}
		if len(old) == 0 {
			return errors.New("the conflict this resolution answered is no longer stored, so its paths are unknown; it can only stay a skip")
		}
		for p := range old {
			paths = append(paths, p)
		}
		sort.Strings(paths)
	}
	if body.Kind == "skip" {
		body.Files = nil
	}
	drops, err := checkAnswer(body.Kind, body.Files, body.Reason, paths, sides, body.AllowUpstreamDrops)
	if err != nil {
		return err
	}
	if len(drops) > 0 {
		return sendDropsRejection(stream, drops)
	}
	files, err := json.Marshal(body.Files)
	if err != nil {
		return err
	}
	if body.ResolvedBy == "" {
		body.ResolvedBy = "human"
	}
	res.Kind, res.Files, res.Reason, res.ResolvedBy = body.Kind, files, body.Reason, body.ResolvedBy
	saved, rr, err := s.Store.ReviseResolution(ctx, *res)
	if err != nil {
		return err
	}
	if saved == nil {
		return fmt.Errorf("resolution %q was deleted while being edited", body.ResolutionID)
	}
	out := map[string]any{"resolution": saved, "rerere_deleted": rr}
	if c == nil && body.Kind == "files" {
		out["unchecked"] = "upstream_drops"
	}
	return execstream.SendFinalJSON(stream, out)
}

// go_format: gofmt a Go source file for the editor. Returns the
// formatted text, or the parse errors (1-based line / column) that stop
// it from being formatted. Pure computation: nothing is run or stored.
func (s *Rebaser) handleGoFormat(_ context.Context, req *pluginpb.ExecuteRequest, stream pluginpb.Plugin_ExecuteServer) error {
	var body struct {
		Content string `json:"content"`
	}
	if err := decodePayload(req, &body); err != nil {
		return err
	}
	return execstream.SendFinalJSON(stream, gitrebase.GoFormat(body.Content))
}

// decisions_save: answers for rows awaiting a decision.
func (s *Rebaser) handleDecisionsSave(ctx context.Context, req *pluginpb.ExecuteRequest, stream pluginpb.Plugin_ExecuteServer) error {
	wf, st, err := s.requireStep(req)
	if err != nil {
		return err
	}
	var body struct {
		Decisions []struct {
			OrigSHA  string `json:"orig_sha"`
			Question string `json:"question"`
			Decision string `json:"decision"`
			Reason   string `json:"reason"`
			Subject  string `json:"subject"`
		} `json:"decisions"`
		DecidedBy string `json:"decided_by"`
	}
	if err := decodePayload(req, &body); err != nil {
		return err
	}
	if len(body.Decisions) == 0 {
		return errors.New("decisions must be non-empty")
	}
	if body.DecidedBy == "" {
		body.DecidedBy = "human"
	}
	// Record each commit's subject from the run's own table when the
	// caller is scoped to a run, so subject-based carry reuse (see
	// job.gate) doesn't depend on the client echoing it correctly.
	subjects := map[string]string{}
	if runID := req.GetWorkflowRunId(); runID != "" && runID != "ad-hoc" {
		rows, err := s.Store.ListCommits(ctx, runID, st)
		if err != nil {
			return err
		}
		for _, r := range rows {
			subjects[r.OrigSHA] = r.Subject
		}
	}
	for i := range body.Decisions {
		if subj, ok := subjects[body.Decisions[i].OrigSHA]; ok {
			body.Decisions[i].Subject = subj
		}
	}
	for _, d := range body.Decisions {
		if d.OrigSHA == "" {
			return errors.New("orig_sha is required")
		}
		if strings.TrimSpace(d.Reason) == "" {
			return fmt.Errorf("a reason is required for %s", short(d.OrigSHA))
		}
		switch d.Question {
		case qClassify:
			if d.Decision != "carry" && d.Decision != "drop" {
				return fmt.Errorf("classify decision for %s must be carry or drop", short(d.OrigSHA))
			}
		case qEmpty:
			if d.Decision != "drop" && d.Decision != "keep_empty" {
				return fmt.Errorf("empty-commit decision for %s must be drop or keep_empty", short(d.OrigSHA))
			}
		default:
			return fmt.Errorf("unknown question %q", d.Question)
		}
	}
	for _, d := range body.Decisions {
		if err := s.Store.UpsertDecision(ctx, store.Decision{
			WorkflowID: wf, StepID: st, OrigSHA: d.OrigSHA, Question: d.Question, Decision: d.Decision,
			Reason: d.Reason, Subject: d.Subject, DecidedBy: body.DecidedBy,
		}); err != nil {
			return err
		}
	}
	return execstream.SendFinalJSON(stream, map[string]any{"saved": len(body.Decisions)})
}

func (s *Rebaser) handleResolutionsList(ctx context.Context, req *pluginpb.ExecuteRequest, stream pluginpb.Plugin_ExecuteServer) error {
	wf, st, err := s.requireStep(req)
	if err != nil {
		return err
	}
	list, err := s.Store.ListResolutions(ctx, wf, st, "")
	if err != nil {
		return err
	}
	n, err := s.Store.CountRerere(ctx, wf, st)
	if err != nil {
		return err
	}
	return execstream.SendFinalJSON(stream, map[string]any{"resolutions": list, "rerere_entries": n})
}

func (s *Rebaser) handleResolutionsDelete(ctx context.Context, req *pluginpb.ExecuteRequest, stream pluginpb.Plugin_ExecuteServer) error {
	wf, st, err := s.requireStep(req)
	if err != nil {
		return err
	}
	var body struct {
		ResolutionID string `json:"resolution_id"`
	}
	if err := decodePayload(req, &body); err != nil {
		return err
	}
	if body.ResolutionID == "" {
		return errors.New("resolution_id is required")
	}
	n, rr, err := s.Store.DeleteResolutions(ctx, wf, st, []string{body.ResolutionID})
	if err != nil {
		return err
	}
	return execstream.SendFinalJSON(stream, map[string]any{"deleted": map[string]int64{"resolutions": n, "rerere": rr}})
}

func (s *Rebaser) handleDecisionsList(ctx context.Context, req *pluginpb.ExecuteRequest, stream pluginpb.Plugin_ExecuteServer) error {
	wf, st, err := s.requireStep(req)
	if err != nil {
		return err
	}
	list, err := s.Store.ListDecisions(ctx, wf, st)
	if err != nil {
		return err
	}
	return execstream.SendFinalJSON(stream, map[string]any{"decisions": list})
}

func (s *Rebaser) handleDecisionsDelete(ctx context.Context, req *pluginpb.ExecuteRequest, stream pluginpb.Plugin_ExecuteServer) error {
	wf, st, err := s.requireStep(req)
	if err != nil {
		return err
	}
	var body struct {
		OrigSHA  string `json:"orig_sha"`
		Question string `json:"question"`
	}
	if err := decodePayload(req, &body); err != nil {
		return err
	}
	if body.OrigSHA == "" || body.Question == "" {
		return errors.New("orig_sha and question are required")
	}
	if err := s.Store.DeleteDecision(ctx, wf, st, body.OrigSHA, body.Question); err != nil {
		return err
	}
	return execstream.SendFinalJSON(stream, map[string]any{"deleted": body.OrigSHA})
}

// rerere_list: a step's rerere entries (metadata only) and what
// produced each one.
func (s *Rebaser) handleRerereList(ctx context.Context, req *pluginpb.ExecuteRequest, stream pluginpb.Plugin_ExecuteServer) error {
	wf, st, err := s.requireStep(req)
	if err != nil {
		return err
	}
	list, err := s.Store.ListRerereMeta(ctx, wf, st)
	if err != nil {
		return err
	}
	return execstream.SendFinalJSON(stream, map[string]any{"entries": list})
}

// memory_delete: selective deletion of a step's memory. Deleting a
// resolution also deletes the rerere entries it produced.
func (s *Rebaser) handleMemoryDelete(ctx context.Context, req *pluginpb.ExecuteRequest, stream pluginpb.Plugin_ExecuteServer) error {
	wf, st, err := s.requireStep(req)
	if err != nil {
		return err
	}
	var body struct {
		ResolutionIDs []string            `json:"resolution_ids"`
		Decisions     []store.DecisionKey `json:"decisions"`
		RerereIDs     []string            `json:"rerere_ids"`
	}
	if err := decodePayload(req, &body); err != nil {
		return err
	}
	if len(body.ResolutionIDs)+len(body.Decisions)+len(body.RerereIDs) == 0 {
		return errors.New("nothing selected")
	}
	counts := map[string]int64{}
	res, rr, err := s.Store.DeleteResolutions(ctx, wf, st, body.ResolutionIDs)
	if err != nil {
		return err
	}
	counts["resolutions"], counts["rerere"] = res, rr
	n, err := s.Store.DeleteRerere(ctx, wf, st, body.RerereIDs)
	if err != nil {
		return err
	}
	counts["rerere"] += n
	if counts["decisions"], err = s.Store.DeleteDecisions(ctx, wf, st, body.Decisions); err != nil {
		return err
	}
	return execstream.SendFinalJSON(stream, map[string]any{"deleted": counts})
}

// memory_wipe: wipe selected categories for this step, or (scope
// "workflow") for every step of the workflow.
func (s *Rebaser) handleMemoryWipe(ctx context.Context, req *pluginpb.ExecuteRequest, stream pluginpb.Plugin_ExecuteServer) error {
	wf, st, err := s.requireStep(req)
	if err != nil {
		return err
	}
	var body struct {
		Scope      string            `json:"scope"` // step | workflow
		Categories store.WipeOptions `json:"categories"`
	}
	if err := decodePayload(req, &body); err != nil {
		return err
	}
	c := body.Categories
	if !c.Resolutions && !c.Decisions && !c.Rerere && !c.Patches && !c.RunHistory {
		return errors.New("select at least one category to wipe")
	}
	switch body.Scope {
	case "step", "":
	case "workflow":
		st = ""
	default:
		return errors.New(`scope must be "step" or "workflow"`)
	}
	counts, err := s.Store.Wipe(ctx, wf, st, c)
	if err != nil {
		return err
	}
	return execstream.SendFinalJSON(stream, map[string]any{"deleted": counts})
}
