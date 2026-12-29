package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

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
