package server

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
)

type accountKey struct{}

// Only explicitly scoped routes can reach the API in account mode.
func (h *handler) accountRoutes(mux http.Handler) http.Handler {
	limited := http.MaxBytesHandler(mux, 16<<10)
	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		switch r.Method + " " + r.URL.EscapedPath() {
		case "POST /api/session":
			limited.ServeHTTP(&responseWriter{ResponseWriter: w}, r)
			return
		case "GET /api/health", "GET /api/settings/users", "POST /api/settings/users", "PUT /api/settings/users/grants":
		default:
			writeError(w, http.StatusForbidden, "unavailable in account mode")
			return
		}
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			if c, err := r.Cookie(sessionCookie); err == nil {
				token = c.Value
			} else {
				token = ""
			}
		}
		user, err := account.Authenticate(r.Context(), sqlc.New(h.AccountDB), token)
		if errors.Is(err, account.ErrDenied) {
			writeError(w, http.StatusUnauthorized, signIn)
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "cannot verify account")
			return
		}
		if r.URL.Path != "/api/health" && user.Role != "admin" {
			writeError(w, http.StatusForbidden, "admin required")
			return
		}
		limited.ServeHTTP(&responseWriter{ResponseWriter: w}, r.WithContext(context.WithValue(r.Context(), accountKey{}, user)))
	}))
}

func (h *handler) ListUsers(ctx context.Context, _ api.ListUsersRequestObject) (api.ListUsersResponseObject, error) {
	if ctx.Value(accountKey{}) == nil {
		return api.ListUsers403JSONResponse{}, nil
	}
	q := sqlc.New(h.AccountDB)
	users, err := q.DirectoryUsers(ctx)
	if err != nil {
		return nil, err
	}
	resources, err := q.DirectoryResources(ctx)
	if err != nil {
		return nil, err
	}
	out := api.ListUsers200JSONResponse{Users: []api.AccountUser{}, Resources: []api.SharedResource{}}
	for _, u := range users {
		out.Users = append(out.Users, api.AccountUser{Id: u.ID, Name: u.Name, Role: u.Role, Disabled: u.DisabledAt.Valid})
	}
	for _, r := range resources {
		i := len(out.Resources) - 1
		if i < 0 || out.Resources[i].Id != r.ID || out.Resources[i].Kind != r.Kind {
			out.Resources = append(out.Resources, api.SharedResource{Id: r.ID, Kind: r.Kind, Name: r.Name, OwnerId: r.OwnerID, Users: []string{}})
			i++
		}
		if r.UserID.Valid {
			out.Resources[i].Users = append(out.Resources[i].Users, r.UserID.String)
		}
	}
	return out, nil
}

func (h *handler) CreateUser(ctx context.Context, req api.CreateUserRequestObject) (api.CreateUserResponseObject, error) {
	actor, ok := ctx.Value(accountKey{}).(sqlc.AuthenticateUserRow)
	if !ok || req.Body == nil {
		return api.CreateUser403JSONResponse{}, nil
	}
	token, err := account.Create(ctx, h.AccountDB, actor.ID, req.Body.Name, string(req.Body.Role))
	if errors.Is(err, account.ErrDenied) {
		return api.CreateUser403JSONResponse{}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.CreateUser201JSONResponse{Token: token}, nil
}

func (h *handler) SetUserGrant(ctx context.Context, req api.SetUserGrantRequestObject) (api.SetUserGrantResponseObject, error) {
	actor, ok := ctx.Value(accountKey{}).(sqlc.AuthenticateUserRow)
	if !ok || req.Body == nil {
		return api.SetUserGrant403JSONResponse{}, nil
	}
	g := account.Grant{Actor: actor.ID, User: req.Body.UserId, Kind: string(req.Body.Kind), ID: req.Body.ResourceId}
	if err := g.Set(ctx, h.AccountDB, req.Body.Allow); errors.Is(err, account.ErrDenied) {
		return api.SetUserGrant403JSONResponse{}, nil
	} else if err != nil {
		return nil, err
	}
	return api.SetUserGrant204Response{}, nil
}
