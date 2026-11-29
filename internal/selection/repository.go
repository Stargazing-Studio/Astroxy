package selection

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
	"github.com/Stargazing-Studio/Astroxy/internal/store"
	"github.com/google/uuid"
	"sort"
	"strings"
	"time"
)

var ErrConflict = errors.New("selection changed; reload before saving")
var ErrForbidden = errors.New("selection belongs to another account")

type Record struct {
	ID        string              `json:"id"`
	Name      string              `json:"name"`
	Kind      string              `json:"kind"`
	Owner     string              `json:"owner"`
	Version   uint64              `json:"version"`
	Spec      model.SelectionSpec `json:"spec"`
	UpdatedAt time.Time           `json:"updatedAt"`
}

type Repository struct{ Store store.ProbeStore }

const prefix = "workbench/selection/"

func (r Repository) Get(ctx context.Context, id string) (Record, error) {
	var rec Record
	err := r.Store.ProbeTransaction(ctx, false, func(tx store.ProbeTx) error {
		raw, err := tx.Get(prefix + id)
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, &rec)
	})
	return rec, err
}

func (r Repository) List(ctx context.Context, owner string) ([]Record, error) {
	out := []Record{}
	err := r.Store.ProbeTransaction(ctx, false, func(tx store.ProbeTx) error {
		return store.WalkProbes(ctx, tx, prefix, func(_ string, raw []byte) error {
			var rec Record
			if err := json.Unmarshal(raw, &rec); err != nil {
				return err
			}
			if rec.Kind == "group" || rec.Owner == owner {
				out = append(out, rec)
			}
			return nil
		})
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out, err
}

func (r Repository) Save(ctx context.Context, rec Record, owner string, admin bool) (Record, error) {
	if rec.Kind != "group" && rec.Kind != "view" {
		return rec, fmt.Errorf("kind must be group or view")
	}
	if rec.Kind == "group" && !admin {
		return rec, ErrForbidden
	}
	if strings.TrimSpace(rec.Name) == "" || len(rec.Name) > 160 || strings.ContainsAny(rec.Name, "\x00\r\n") {
		return rec, fmt.Errorf("name must be 1–160 bytes without control characters")
	}
	if err := rec.Spec.Validate(); err != nil {
		return rec, err
	}
	if rec.Kind == "group" && rec.Spec.Capability != "" {
		return rec, fmt.Errorf("business groups use format-specific capability at output time; omit capability")
	}
	if rec.Kind == "group" && len(rec.Spec.Statuses) > 0 && (len(rec.Spec.Statuses) != 1 || rec.Spec.Statuses[0] != "healthy") {
		return rec, fmt.Errorf("business groups must use healthy nodes")
	}
	creating := rec.ID == ""
	if creating {
		rec.ID = uuid.NewString()
	}
	err := r.Store.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error {
		if !creating {
			raw, err := tx.Get(prefix + rec.ID)
			if err != nil {
				return err
			}
			var old Record
			if err = json.Unmarshal(raw, &old); err != nil {
				return err
			}
			if old.Kind != rec.Kind || old.Kind == "view" && old.Owner != owner || old.Kind == "group" && !admin {
				return ErrForbidden
			}
			if old.Version != rec.Version {
				return ErrConflict
			}
			rec.Owner = old.Owner
		} else {
			rec.Owner = owner
			rec.Version = 0
			rows, err := tx.List(prefix)
			if err != nil {
				return err
			}
			if len(rows) >= 2000 {
				return fmt.Errorf("selection limit reached (2000)")
			}
		}
		rec.Version++
		rec.UpdatedAt = time.Now().UTC()
		raw, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		return tx.Put(prefix+rec.ID, raw)
	})
	return rec, err
}

func (r Repository) Delete(ctx context.Context, id, owner string, admin bool, version uint64) error {
	return r.Store.ProbeTransaction(ctx, true, func(tx store.ProbeTx) error {
		raw, err := tx.Get(prefix + id)
		if err != nil {
			return err
		}
		var rec Record
		if err = json.Unmarshal(raw, &rec); err != nil {
			return err
		}
		if rec.Kind == "view" && rec.Owner != owner || rec.Kind == "group" && !admin {
			return ErrForbidden
		}
		if version != rec.Version {
			return ErrConflict
		}
		refs, err := tx.List("workbench/reference/" + id + "/")
		if err != nil {
			return err
		}
		if len(refs) > 0 {
			return fmt.Errorf("selection is referenced; remove its references first: %w", ErrConflict)
		}
		return tx.Delete(prefix + id)
	})
}
