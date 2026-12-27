package review

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
)

// Reference distinguishes a manual trade from a broker closing with the same ID.
type Reference struct {
	closing bool
	id      string
}

func ReferenceFor(tradeID, closeID string) Reference {
	if closeID != "" {
		return Reference{closing: true, id: closeID}
	}
	return Reference{id: tradeID}
}

// Patch preserves omitted fields. Empty strings and empty arrays explicitly clear them.
type Patch struct {
	Rating *string `json:"rating"`
	Tags   []Tag   `json:"tags"`
}

type Change struct {
	rating *string
	tags   []Tag
}

func (p Patch) Normalize() (Change, error) {
	var change Change
	if p.Rating == nil && p.Tags == nil {
		return change, errors.New("请提供交易评级或标签")
	}
	if p.Rating != nil {
		rating := *p.Rating
		switch rating {
		case "", "A", "B", "C":
			change.rating = &rating
		default:
			return Change{}, errors.New("评级仅支持 A、B、C 或清除")
		}
	}
	if p.Tags != nil {
		tags, err := NormalizeTags(p.Tags)
		if err != nil {
			return Change{}, err
		}
		change.tags = tags
	}
	return change, nil
}

func (c Change) Tags() []Tag { return slices.Clone(c.tags) }

func (c Change) Apply(ctx context.Context, tx *sql.Tx, ref Reference) error {
	if c.tags != nil {
		var err error
		if len(c.tags) == 0 {
			_, err = tx.ExecContext(ctx, "DELETE FROM trade_tags WHERE is_closing=? AND ref_id=?", ref.closing, ref.id)
		} else {
			data, e := json.Marshal(c.tags)
			if e != nil {
				return e
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO trade_tags(is_closing,ref_id,tags_json) VALUES(?,?,?)
			AS incoming ON DUPLICATE KEY UPDATE tags_json=incoming.tags_json`, ref.closing, ref.id, string(data))
		}
		if err != nil {
			return err
		}
	}
	if c.rating == nil {
		return nil
	}
	if *c.rating == "" {
		_, err := tx.ExecContext(ctx, "DELETE FROM trade_ratings WHERE is_closing=? AND ref_id=?", ref.closing, ref.id)
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO trade_ratings(is_closing,ref_id,rating) VALUES(?,?,?)
			AS incoming ON DUPLICATE KEY UPDATE rating=incoming.rating`, ref.closing, ref.id, *c.rating)
	return err
}

func Clear(ctx context.Context, tx *sql.Tx, ref Reference) error {
	empty := ""
	return (Change{tags: []Tag{}, rating: &empty}).Apply(ctx, tx, ref)
}
