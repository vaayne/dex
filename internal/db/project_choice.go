package db

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"strings"

	"github.com/vaayne/dex/internal/db/sqlc"
)

// ProjectChoice preserves omission until the caller's trusted Session is known.
type ProjectChoice struct{ id *string }

func (p *ProjectChoice) UnmarshalJSON(data []byte) error {
	var id *string
	if err := json.Unmarshal(data, &id); err != nil {
		return err
	}
	if id == nil || strings.TrimSpace(*id) != *id {
		return errors.New("invalid projectId")
	}
	p.id = id
	return nil
}

// Tools have authority only within the initiating Session's Project.
func (p ProjectChoice) Matches(source sql.NullString) bool {
	return p.id == nil || *p.id == source.String
}

// OwnerProject resolves an independent root. An HTTP request has no ambient Session.
func (p ProjectChoice) OwnerProject(ctx context.Context, q *sqlc.Queries) (sql.NullString, error) {
	if p.id == nil || *p.id == "" {
		return sql.NullString{}, nil
	}
	project, err := q.GetProject(ctx, *p.id)
	if err != nil {
		return sql.NullString{}, err
	}
	id := sql.NullString{String: project.ID, Valid: true}
	ok, err := q.ValidProjectMain(ctx, sqlc.ValidProjectMainParams{SessionID: project.MainSessionID, ProjectID: id})
	if err != nil {
		return sql.NullString{}, err
	}
	if !ok {
		return sql.NullString{}, sql.ErrNoRows
	}
	return id, nil
}

func (p ProjectChoice) MarshalJSON() ([]byte, error) { return json.Marshal(p.id) }
