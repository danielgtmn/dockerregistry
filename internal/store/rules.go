package store

import (
	"context"
	"time"

	"github.com/ownlabs-dev/ablage"
)

// Rule is a retention rule: for the repositories matching Repositories,
// keep the Keep newest tags (nil: all of them) and every tag matching one
// of KeepTags. Rules are tried in order; the first that matches decides.
type Rule struct {
	ID           string
	Position     int64
	Repositories string
	Keep         *int
	KeepTags     []string
	CreatedAt    time.Time
}

func ruleOf(r ruleRow) Rule {
	return Rule{ID: r.ID, Position: r.Position, Repositories: r.Repositories, Keep: r.Keep, KeepTags: r.KeepTags, CreatedAt: r.CreatedAt}
}

// Rules lists the retention rules in the order they are tried.
func (s *Store) Rules(ctx context.Context) ([]Rule, error) {
	rows, err := s.r.rules.Find(ctx, ablage.Query{OrderBy: []ablage.Order{ablage.Asc("position")}})
	if err != nil {
		return nil, err
	}
	out := make([]Rule, len(rows))
	for i, r := range rows {
		out[i] = ruleOf(r)
	}
	return out, nil
}

// AddRule adds a rule after the existing ones.
func (s *Store) AddRule(ctx context.Context, r Rule) (Rule, error) {
	if r.Repositories == "" {
		return Rule{}, invalidf("a rule needs a pattern for the repositories it applies to, such as ** for all")
	}
	if r.Keep != nil && *r.Keep < 0 {
		return Rule{}, invalidf("the number of tags to keep cannot be negative")
	}
	var out Rule
	err := s.tx(ctx, func(rs repos) error {
		last, err := rs.rules.Find(ctx, ablage.Query{OrderBy: []ablage.Order{ablage.Desc("position")}, Limit: 1})
		if err != nil {
			return err
		}
		row := ruleRow{Position: 1, Repositories: r.Repositories, Keep: r.Keep, KeepTags: r.KeepTags, CreatedAt: s.now()}
		if len(last) > 0 {
			row.Position = last[0].Position + 1
		}
		if err := rs.rules.Create(ctx, &row); err != nil {
			return err
		}
		out = ruleOf(row)
		return nil
	})
	return out, err
}

// DeleteRule removes a rule.
func (s *Store) DeleteRule(ctx context.Context, id string) error {
	n, err := s.r.rules.DeleteWhere(ctx, ablage.Eq("id", id))
	if err != nil {
		return err
	}
	if n == 0 {
		return notFoundf("retention rule %s not found", id)
	}
	return nil
}
