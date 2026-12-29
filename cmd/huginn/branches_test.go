package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestBranchesImplementers(t *testing.T) {
	r := shop(t)
	r.Git("checkout", "-q", "master")
	const sink = "package billing\n\ntype Sink interface {\n\tPut(n int)\n"
	r.Commit("sink", map[string]string{"billing/sink.go": sink + "}\n"})
	r.Git("branch", "-D", "feature")
	r.Git("checkout", "-q", "-b", "flush", "master")
	r.Commit("flush", map[string]string{"billing/sink.go": sink + "\tFlush()\n}\n"})
	r.Git("checkout", "-q", "-b", "log", "master")
	r.Commit("log", map[string]string{"billing/log.go": "package billing\n\ntype Log struct{}\n\nfunc (Log) Put(n int) {}\n"})
	var out, errOut bytes.Buffer
	if err := compareBranches(context.Background(), &out, &errOut, []string{"-C", r.Dir}); err != nil {
		t.Fatal(err)
	}
	want := "  flush adds Flush to billing.Sink, which log starts to implement\n      by billing.Log  billing/log.go:3  (approx.)\n"
	if !strings.Contains(out.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, out.String())
	}
}

func TestBranches(t *testing.T) {
	r := shop(t)
	r.Git("checkout", "-q", "-b", "currency", "master")
	r.Commit("currency", map[string]string{
		"billing/billing.go": "package billing\n\nfunc Charge(n int, currency string) int { return n }\n",
	})
	var out, errOut bytes.Buffer
	if err := compareBranches(context.Background(), &out, &errOut, []string{"-C", r.Dir}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"2 branches compared, to be merged into master\n",
		"1 pair: 1 conflict · 0 risk · 0 stacked · 0 independent\n",
		"[conflict] currency ↔ feature\n",
		"  both change billing.Charge\n      currency: signature  billing/billing.go:3\n",
		"  currency changes the signature of billing.Charge, which feature starts to use\n      in web.Serve  web/web.go:5\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if errOut.Len() > 0 {
		t.Errorf("stderr: %s", errOut.String())
	}
}
