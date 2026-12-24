package filter

import (
	"slices"
	"testing"

	"github.com/aminshahid573/tracepipe/internal/parser"
)

func TestServiceFilterZeroValueAndAllServices(t *testing.T) {
	var zero ServiceFilter
	all := AllServices()
	if !zero.Equal(all) {
		t.Fatal("zero ServiceFilter != AllServices()")
	}
	if zero.Active() || zero.Len() != 0 || zero.String() != "" || zero.Services() != nil {
		t.Fatalf("unexpected zero ServiceFilter state: active=%v len=%d str=%q svcs=%v",
			zero.Active(), zero.Len(), zero.String(), zero.Services())
	}
	if zero.Contains("api") || zero.Contains("") {
		t.Fatal("inactive ServiceFilter.Contains should return false")
	}

	// Inactive filter matches every entry including entries with empty Service.
	for _, svc := range []string{"", "api", "payment", "auth"} {
		if !zero.MatchEntry(parser.Entry{Service: svc}) {
			t.Errorf("inactive MatchEntry(Service=%q) = false, want true", svc)
		}
	}

	// Empty-only input produces inactive filter.
	empty := NewServiceFilter("", "")
	if empty.Active() || !empty.Equal(AllServices()) {
		t.Fatalf("NewServiceFilter(\"\", \"\") should be inactive, got %+v", empty)
	}
}

func TestServiceFilterSingleAndMultiSelectExcludesEmptyService(t *testing.T) {
	// Single service.
	single := NewServiceFilter("payment", "", "payment")
	if !single.Active() || single.Len() != 1 {
		t.Fatalf("single state: active=%v len=%d, want true/1", single.Active(), single.Len())
	}
	if !single.Contains("payment") || single.Contains("auth") || single.Contains("") {
		t.Fatal("unexpected single.Contains results")
	}
	if single.String() != "svc:payment" {
		t.Fatalf("single.String() = %q, want %q", single.String(), "svc:payment")
	}
	if !single.MatchEntry(parser.Entry{Service: "payment"}) {
		t.Error("single should match payment")
	}
	if single.MatchEntry(parser.Entry{Service: "auth"}) {
		t.Error("single should not match auth")
	}
	if single.MatchEntry(parser.Entry{Service: "PAYMENT"}) {
		t.Error("single should match exact service name only")
	}
	if single.MatchEntry(parser.Entry{Service: ""}) {
		t.Error("active single ServiceFilter must exclude entries with empty Service")
	}

	// Multi-service (deduplicated, canonically sorted).
	multi := NewServiceFilter("payment", "auth", "", "orders", "auth")
	if !multi.Active() || multi.Len() != 3 {
		t.Fatalf("multi state: active=%v len=%d, want true/3", multi.Active(), multi.Len())
	}
	wantSvcs := []string{"auth", "orders", "payment"}
	gotSvcs := multi.Services()
	if !slices.Equal(gotSvcs, wantSvcs) {
		t.Fatalf("Services() = %v, want %v", gotSvcs, wantSvcs)
	}
	// Mutating returned slice must not mutate ServiceFilter.
	gotSvcs[0] = "tampered"
	if !slices.Equal(multi.Services(), wantSvcs) {
		t.Fatalf("Services() mutated internal state: %v", multi.Services())
	}
	if multi.String() != "svc:auth,orders,payment" {
		t.Fatalf("multi.String() = %q, want %q", multi.String(), "svc:auth,orders,payment")
	}
	if !multi.Equal(NewServiceFilter("orders", "payment", "auth")) {
		t.Fatal("Equal should be order-independent")
	}
	if multi.Equal(single) {
		t.Fatal("multi should not equal single")
	}

	cases := []struct {
		svc  string
		want bool
	}{
		{"auth", true},
		{"orders", true},
		{"payment", true},
		{"postgres", false},
		{"", false}, // Active ServiceFilter must exclude empty Service.
	}
	for _, tc := range cases {
		if got := multi.MatchEntry(parser.Entry{Service: tc.svc}); got != tc.want {
			t.Errorf("multi.MatchEntry(Service=%q) = %v, want %v", tc.svc, got, tc.want)
		}
	}
}

func TestServiceFilterComposesWithAndMatcher(t *testing.T) {
	srch, err := CompileSearch("timeout", false)
	if err != nil {
		t.Fatalf("CompileSearch: %v", err)
	}
	composed := And(ErrorsOnly(), NewServiceFilter("payment", "orders"), srch)

	entries := []struct {
		entry parser.Entry
		want  bool
	}{
		{parser.Entry{Level: parser.LevelError, Service: "payment", Message: "gateway timeout"}, true},
		{parser.Entry{Level: parser.LevelError, Service: "orders", Message: "db timeout"}, true},
		{parser.Entry{Level: parser.LevelWarn, Service: "payment", Message: "gateway timeout"}, false},
		{parser.Entry{Level: parser.LevelError, Service: "auth", Message: "gateway timeout"}, false},
		{parser.Entry{Level: parser.LevelError, Service: "", Message: "gateway timeout"}, false},
		{parser.Entry{Level: parser.LevelError, Service: "payment", Message: "card declined"}, false},
	}
	for i, tc := range entries {
		if got := composed.MatchEntry(tc.entry); got != tc.want {
			t.Errorf("case %d (%+v): got %v, want %v", i, tc.entry, got, tc.want)
		}
	}
}
