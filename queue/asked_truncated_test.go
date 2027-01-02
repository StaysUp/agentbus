package queue

import (
	"strings"
	"testing"
)

func TestCommandPromptHonorsTruncatedFlag(t *testing.T) {
	t.Parallel()
	code := 0
	j := Job{
		Turn:   "t_cmd",
		State:  Finished,
		Spec:   Spec{Command: "printf ..."},
		Result: mustResult(Result{ExitCode: &code, Output: "\uFFFDa\n", OutputBytes: 3, Truncated: true}),
	}
	got := CommandPrompt(j)
	if !strings.Contains(got, "The end of its output (truncated; 3 bytes read in all):") || strings.Contains(got, "Its output:") {
		t.Fatalf("unexpected CommandPrompt output:\n%s", got)
	}

	emptyCut := Job{
		Turn:   "t_cmd_empty",
		State:  Finished,
		Spec:   Spec{Command: "printf ..."},
		Result: mustResult(Result{ExitCode: &code, Output: "", OutputBytes: 16384, Truncated: true}),
	}
	gotEmpty := CommandPrompt(emptyCut)
	if !strings.Contains(gotEmpty, "truncated and no output was retained (16384 bytes read in all)") || strings.Contains(gotEmpty, "It wrote no output.") {
		t.Fatalf("unexpected empty truncated CommandPrompt output:\n%s", gotEmpty)
	}

	legacyDropped := Job{
		Turn:   "t_cmd_legacy",
		State:  Finished,
		Spec:   Spec{Command: "printf ..."},
		Result: mustResult(Result{ExitCode: &code, Output: "", OutputBytes: 42}),
	}
	gotLegacy := CommandPrompt(legacyDropped)
	if !strings.Contains(gotLegacy, "Its output was not retained (42 bytes read in all).") || strings.Contains(gotLegacy, "It wrote no output.") || strings.Contains(gotLegacy, "truncated") {
		t.Fatalf("unexpected legacy empty CommandPrompt output:\n%s", gotLegacy)
	}

	collapsed := Job{
		Turn:   "t_cmd_collapsed",
		State:  Finished,
		Spec:   Spec{Command: "printf ..."},
		Result: mustResult(Result{ExitCode: &code, Output: "\uFFFD\n", OutputBytes: 5, Truncated: false}),
	}
	gotCollapsed := CommandPrompt(collapsed)
	if !strings.Contains(gotCollapsed, "\nIts output:\n") || strings.Contains(gotCollapsed, "The end of its output") || strings.Contains(gotCollapsed, "the last 4 of 5 bytes") {
		t.Fatalf("unexpected collapsed-UTF8 CommandPrompt output:\n%s", gotCollapsed)
	}
	if _, cut := commandOutput(Result{Output: "\uFFFD\n", OutputBytes: 5, Truncated: false}); cut != "" {
		t.Fatalf("expected empty cut for untruncated collapsed UTF-8 output, got %q", cut)
	}

	truncShort := Job{
		Turn:   "t_cmd_trunc_short",
		State:  Finished,
		Spec:   Spec{Command: "printf ..."},
		Result: mustResult(Result{ExitCode: &code, Output: "\uFFFD\n", OutputBytes: 16385, Truncated: true}),
	}
	gotTruncShort := CommandPrompt(truncShort)
	if !strings.Contains(gotTruncShort, "The end of its output (the last 4 of 16385 bytes):") {
		t.Fatalf("unexpected truncated shorter-UTF8 CommandPrompt output:\n%s", gotTruncShort)
	}

	execCutFFFD := Job{
		Turn:   "t_cmd_exec_fffd",
		State:  Finished,
		Spec:   Spec{Command: "printf ..."},
		Result: mustResult(Result{ExitCode: &code, Output: "\uFFFDtail\n", OutputBytes: 20000, Truncated: true}),
	}
	gotExecCutFFFD := CommandPrompt(execCutFFFD)
	if !strings.Contains(gotExecCutFFFD, "The end of its output (the last 8 of 20000 bytes):") {
		t.Fatalf("unexpected cut exec U+FFFD CommandPrompt output:\n%s", gotExecCutFFFD)
	}

	legacyExecCutFFFD := Job{
		Turn:   "t_cmd_exec_legacy_fffd",
		State:  Finished,
		Spec:   Spec{Command: "printf ..."},
		Result: mustResult(Result{ExitCode: &code, Output: "\uFFFDtail\n", OutputBytes: 108905, Truncated: false}),
	}
	gotLegacyExecCutFFFD := CommandPrompt(legacyExecCutFFFD)
	if !strings.Contains(gotLegacyExecCutFFFD, "The end of its output (the last 8 of 108905 bytes):") {
		t.Fatalf("unexpected legacy cut exec U+FFFD CommandPrompt output:\n%s", gotLegacyExecCutFFFD)
	}

	execCutSmallFFFD := Job{
		Turn:   "t_cmd_exec_small_fffd",
		State:  Finished,
		Spec:   Spec{Command: "printf ..."},
		Result: mustResult(Result{ExitCode: &code, Output: "\uFFFDtail\n", OutputBytes: 16, Truncated: true}),
	}
	gotExecCutSmallFFFD := CommandPrompt(execCutSmallFFFD)
	if !strings.Contains(gotExecCutSmallFFFD, "The end of its output (the last 8 of 16 bytes):") {
		t.Fatalf("unexpected small cut exec U+FFFD CommandPrompt output:\n%s", gotExecCutSmallFFFD)
	}
}
