package settings

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"uuid"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
)

// Prompts is the shared Prompt library. A scoped copy checks the input in the
// same transaction as the operation.
type Prompts struct {
	db      *sql.DB
	changes *change.Broker
	check   func(context.Context, *sqlc.Queries) error
}

func NewPrompts(db *sql.DB, changes *change.Broker) Prompts {
	return Prompts{db: db, changes: changes}
}

func (p Prompts) Scoped(check func(context.Context, *sqlc.Queries) error) Prompts {
	p.check = check
	return p
}

func promptOperation[T any](ctx context.Context, p Prompts, write bool, run func(*sqlc.Queries) (T, error)) (T, error) {
	var zero T
	q := sqlc.New(p.db)
	if p.check == nil {
		result, err := run(q)
		if write && err == nil {
			p.changes.Publish(change.TopicPrompts)
		}
		return result, err
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	defer func() { _ = tx.Rollback() }()
	q = q.WithTx(tx)
	if write {
		if err := q.LockOperations(ctx); err != nil {
			return zero, err
		}
	}
	if err := p.check(ctx, q); err != nil {
		return zero, err
	}
	result, err := run(q)
	if err != nil {
		return zero, err
	}
	if err := tx.Commit(); err != nil {
		return zero, err
	}
	if write {
		p.changes.Publish(change.TopicPrompts)
	}
	return result, nil
}

func (p Prompts) List(ctx context.Context) (api.PromptList, error) {
	return promptOperation(ctx, p, false, func(q *sqlc.Queries) (api.PromptList, error) {
		rows, err := q.ListPrompts(ctx)
		result := api.PromptList{Prompts: make([]api.PromptSummary, 0, len(rows))}
		for _, row := range rows {
			result.Prompts = append(result.Prompts, api.PromptSummary{Id: row.ID, Name: row.Name})
		}
		return result, err
	})
}

func (p Prompts) Get(ctx context.Context, id string) (api.Prompt, error) {
	return promptOperation(ctx, p, false, func(q *sqlc.Queries) (api.Prompt, error) {
		row, err := q.GetPrompt(ctx, id)
		return promptResult(row, err)
	})
}

var promptName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func (p Prompts) Create(ctx context.Context, input api.PromptInput) (api.Prompt, error) {
	return p.save(ctx, uuid.NewV7().String(), input, true, nil)
}

func (p Prompts) Update(ctx context.Context, id string, input api.PromptInput) (api.Prompt, error) {
	return p.UpdateIfCurrent(ctx, id, input, nil)
}

func (p Prompts) UpdateIfCurrent(ctx context.Context, id string, input api.PromptInput, expected *api.PromptInput) (api.Prompt, error) {
	return p.save(ctx, id, input, false, expected)
}

func (p Prompts) save(ctx context.Context, id string, input api.PromptInput, create bool, expected *api.PromptInput) (api.Prompt, error) {
	return promptOperation(ctx, p, true, func(q *sqlc.Queries) (api.Prompt, error) {
		name := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(input.Name), "/"))
		if !promptName.MatchString(name) {
			return api.Prompt{}, fmt.Errorf("%w: use 1–64 letters, digits, hyphens, or underscores and start with a letter or digit", ErrInvalid)
		}
		// Keep the names and aliases of the composer built-ins reserved.
		switch name {
		case "clear", "new", "compact":
			return api.Prompt{}, fmt.Errorf("%w: /%s is a built-in command", ErrConflict, name)
		}
		if strings.TrimSpace(input.Body) == "" {
			return api.Prompt{}, fmt.Errorf("%w: enter a Prompt body", ErrInvalid)
		}
		if create {
			row, err := q.CreatePrompt(ctx, sqlc.CreatePromptParams{ID: id, Name: name, Body: input.Body})
			return promptResult(row, err)
		}
		params := sqlc.UpdatePromptParams{ID: id, Name: name, Body: input.Body}
		if expected != nil {
			params.ExpectedName = sql.NullString{String: expected.Name, Valid: true}
			params.ExpectedBody = sql.NullString{String: expected.Body, Valid: true}
		}
		row, err := q.UpdatePrompt(ctx, params)
		if expected != nil && errors.Is(err, sql.ErrNoRows) {
			return api.Prompt{}, fmt.Errorf("%w: the saved Prompt changed or was deleted", ErrConflict)
		}
		return promptResult(row, err)
	})
}

func promptResult(row sqlc.Prompt, err error) (api.Prompt, error) {
	if isUniqueConstraintErr(err) {
		return api.Prompt{}, fmt.Errorf("%w: a Prompt with this name already exists", ErrConflict)
	}
	return api.Prompt{Id: row.ID, Name: row.Name, Body: row.Body}, err
}

func (p Prompts) Delete(ctx context.Context, id string) error {
	_, err := promptOperation(ctx, p, true, func(q *sqlc.Queries) (int64, error) {
		n, err := q.DeletePrompt(ctx, id)
		if err == nil && n == 0 {
			err = ErrNotFound
		}
		return n, err
	})
	return err
}
