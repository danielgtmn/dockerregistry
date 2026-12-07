package retention

import (
	"slices"
	"testing"
	"time"
)

func at(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return &t
}

func tags(ds []TagDecision) []string {
	var out []string
	for _, d := range ds {
		out = append(out, d.Tag)
	}
	return out
}

// Ported from docker-cleanup test/retention.test.ts: "keeps the newest
// eligible tags up to retentionCount".
func TestKeepsNewestEligibleTags(t *testing.T) {
	older, newer := at("2020-01-01T00:00:00Z"), at("2024-01-01T00:00:00Z")
	decisions := []TagDecision{
		{Tag: "a", Digest: "d1", CreatedAt: older},
		{Tag: "b", Digest: "d2", CreatedAt: newer},
		{Tag: "latest", Digest: "d3", Protected: true, CreatedAt: newer},
	}
	if got := tags(SelectTagsToPrune(decisions, 1)); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("prune = %v, want [a]", got)
	}
	if got := tags(SortEligibleByNewestFirst(decisions)); !slices.Equal(got, []string{"b", "a"}) {
		t.Fatalf("sorted = %v, want [b a]", got)
	}
}

func TestUnknownBuildTimesComeLastInLexicalOrder(t *testing.T) {
	decisions := []TagDecision{
		{Tag: "zeta"},
		{Tag: "alpha"},
		{Tag: "v2", CreatedAt: at("2024-02-01T00:00:00Z")},
		{Tag: "v1", CreatedAt: at("2024-01-01T00:00:00Z")},
		{Tag: "same-b", CreatedAt: at("2023-01-01T00:00:00Z")},
		{Tag: "same-a", CreatedAt: at("2023-01-01T00:00:00Z")},
	}
	want := []string{"v2", "v1", "same-a", "same-b", "alpha", "zeta"}
	if got := tags(SortEligibleByNewestFirst(decisions)); !slices.Equal(got, want) {
		t.Fatalf("sorted = %v, want %v", got, want)
	}
	if got := tags(SelectTagsToPrune(decisions, 4)); !slices.Equal(got, []string{"alpha", "zeta"}) {
		t.Fatalf("prune = %v", got)
	}
}

func TestKeepZeroPrunesEveryUnprotectedTag(t *testing.T) {
	decisions := []TagDecision{{Tag: "a"}, {Tag: "latest", Protected: true}, {Tag: "b"}}
	if got := tags(SelectTagsToPrune(decisions, 0)); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("prune = %v", got)
	}
	if got := SelectTagsToPrune(decisions, 5); len(got) != 0 {
		t.Fatalf("keep more than there are: prune = %v", got)
	}
}

func TestMatchesAnyPattern(t *testing.T) {
	cases := []struct {
		pattern, value string
		want           bool
	}{
		{"latest", "latest", true},
		{"latest", "latest2", false},
		{"release-*", "release-1.2", true},
		{"release-*", "release-", true},
		{"release-*", "pre-release-1", false},
		{"v?", "v1", true},
		{"v?", "v10", false},
		{"v[0-9]*", "v1.2", true},
		{"v[!0-9]*", "v1.2", false},
		{"v[!0-9]*", "vx", true},
		{"{main,develop}", "develop", true},
		{"{main,develop}", "feature", false},
		{"sha-{a,b}*", "sha-b123", true},
		{"*", "team/app", false},
		{"*", ".hidden", true}, // dot: true, as docker-cleanup set it
		{"team/*", "team/app", true},
		{"team/*", "team/app/worker", false},
		{"team/**", "team/app/worker", true},
		{"team/**", "team", true},
		{"**", "a/b/c", true},
		{"**/worker", "a/b/worker", true},
		{"**/worker", "worker", true},
		{"a/**/z", "a/z", true},
		{"a/**/z", "a/b/c/z", true},
		{`v\*`, "v*", true},
		{`v\*`, "v1", false},
		{"Latest", "latest", false},
	}
	for _, c := range cases {
		if got := MatchesAnyPattern(c.value, []string{c.pattern}); got != c.want {
			t.Errorf("%q matches %q = %v, want %v", c.pattern, c.value, got, c.want)
		}
	}
	if MatchesAnyPattern("x", nil) {
		t.Error("no patterns must match nothing")
	}
	if !MatchesAnyPattern("release-1", []string{"latest", "release-*"}) {
		t.Error("any of several patterns must match")
	}
}

func TestCheckPattern(t *testing.T) {
	for _, bad := range []string{"", " ", "{a,b", `v\`} {
		if CheckPattern(bad) == nil {
			t.Errorf("CheckPattern(%q) = nil, want an error", bad)
		}
	}
	for _, good := range []string{"**", "team/*", "{a,b}", "[abc]"} {
		if err := CheckPattern(good); err != nil {
			t.Errorf("CheckPattern(%q) = %v", good, err)
		}
	}
}

func TestSchedule(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		expr string
		loc  *time.Location
		from string
		want string
	}{
		{"0 3 * * *", time.UTC, "2026-12-07T02:59:59Z", "2026-12-07T03:00:00Z"},
		{"0 3 * * *", time.UTC, "2026-12-07T03:00:00Z", "2026-12-08T03:00:00Z"},
		{"*/15 * * * *", time.UTC, "2026-12-07T10:07:00Z", "2026-12-07T10:15:00Z"},
		{"0 4 * * mon", time.UTC, "2026-12-07T05:00:00Z", "2026-12-14T04:00:00Z"}, // 7 Dec 2026 is a Monday
		{"0 0 1 jan *", time.UTC, "2026-12-07T00:00:00Z", "2027-01-01T00:00:00Z"},
		{"30 2 * * 1-5", time.UTC, "2026-12-11T03:00:00Z", "2026-12-14T02:30:00Z"},
		{"@hourly", time.UTC, "2026-12-07T10:00:00Z", "2026-12-07T11:00:00Z"},
		{"*/10 * * * * *", time.UTC, "2026-12-07T10:00:01Z", "2026-12-07T10:00:10Z"},
		{"0 3 * * *", berlin, "2026-12-07T00:00:00Z", "2026-12-07T02:00:00Z"},
		{"0 0 13 * 5", time.UTC, "2026-12-07T00:00:00Z", "2026-12-11T00:00:00Z"}, // day 13 or a Friday
		{"0 0 * * 7", time.UTC, "2026-12-07T00:00:00Z", "2026-12-13T00:00:00Z"},  // 7 is Sunday
	}
	for _, c := range cases {
		s, err := ParseSchedule(c.expr, c.loc)
		if err != nil {
			t.Fatalf("%s: %v", c.expr, err)
		}
		got := s.Next(*at(c.from)).UTC().Format(time.RFC3339)
		if got != c.want {
			t.Errorf("%s from %s: next = %s, want %s", c.expr, c.from, got, c.want)
		}
	}
	for _, bad := range []string{"", "* * *", "60 * * * *", "* 24 * * *", "*/0 * * * *", "0 0 0 * *", "x * * * *"} {
		if _, err := ParseSchedule(bad, nil); err == nil {
			t.Errorf("ParseSchedule(%q) = nil error", bad)
		}
	}
	s, _ := ParseSchedule("0 0 30 2 *", nil)
	if !s.Next(time.Now()).IsZero() {
		t.Error("30 February must never come")
	}
}
