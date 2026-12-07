// Package retention deletes old tags and then the data nobody needs any
// more: per repository it keeps the newest tags of the first matching
// rule (plus every tag matching the rule's patterns), and garbage
// collection removes manifests without tags and blobs no manifest uses.
//
// The selection of tags is a port of docker-cleanup
// (github.com/danielgtmn/docker-cleanup, src/policy), which did the same
// from outside over the registry API.
package retention

import (
	"slices"
	"strings"
	"time"
)

// TagDecision is one tag of a repository with what decides whether it
// stays: Protected tags always stay, the others are sorted by CreatedAt
// (when the image was built; nil when unknown).
type TagDecision struct {
	Tag       string
	Digest    string
	Protected bool
	CreatedAt *time.Time
}

// SortEligibleByNewestFirst returns the tags that are not protected,
// newest first. Tags with a build time come before those without; tags
// without one, and tags with the same time, are in lexical order.
func SortEligibleByNewestFirst(decisions []TagDecision) []TagDecision {
	var eligible []TagDecision
	for _, d := range decisions {
		if !d.Protected {
			eligible = append(eligible, d)
		}
	}
	slices.SortStableFunc(eligible, func(a, b TagDecision) int {
		switch {
		case a.CreatedAt != nil && b.CreatedAt != nil:
			if c := b.CreatedAt.Compare(*a.CreatedAt); c != 0 {
				return c
			}
		case a.CreatedAt != nil:
			return -1
		case b.CreatedAt != nil:
			return 1
		}
		return strings.Compare(a.Tag, b.Tag)
	})
	return eligible
}

// SelectTagsToPrune returns the tags to delete: every tag that is not
// protected, except the keep newest.
func SelectTagsToPrune(decisions []TagDecision, keep int) []TagDecision {
	sorted := SortEligibleByNewestFirst(decisions)
	if keep >= len(sorted) {
		return nil
	}
	return sorted[max(keep, 0):]
}
