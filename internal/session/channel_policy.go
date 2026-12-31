package session

import (
	"context"
	"errors"
	"strings"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/notify"
)

// ErrChannelUnauthorized means the channel has no authority for this operation.
var ErrChannelUnauthorized = errors.New("channel input is not authorized")

// ChannelRoute describes how a channel peer can interact with a Session.
type ChannelRoute struct {
	User  bool
	Quote bool
}

// ChannelPolicy is bound before recovery. Write checks use the caller's writer and do not call the network.
type ChannelPolicy struct {
	CheckPeer       func(peer string) error
	CheckInputIn    func(ctx context.Context, q *sqlc.Queries, botID, peer string, input ChannelContext) error
	CheckCommandIn  func(ctx context.Context, q *sqlc.Queries, source, botID string, sessionID int64) error
	Route           func(peer string) ChannelRoute
	ShapeAttachment notify.ShapeAttachment
}

func (s *Service) ConfigureChannelPolicy(policy ChannelPolicy) {
	s.channelPolicy = policy
}

func (s *Service) checkChannelPeer(peer string) error {
	if s.channelPolicy.CheckPeer == nil {
		return ErrChannelUnauthorized
	}
	return s.channelPolicy.CheckPeer(peer)
}

func (s *Service) checkChannelInput(ctx context.Context, q *sqlc.Queries, botID, peer string, source ChannelContext) error {
	if s.channelPolicy.CheckInputIn == nil {
		return ErrChannelUnauthorized
	}
	return s.channelPolicy.CheckInputIn(ctx, q, botID, peer, source)
}

func (s *Service) checkChannelCommand(ctx context.Context, q *sqlc.Queries, source, botID string, sessionID int64) error {
	if s.channelPolicy.CheckCommandIn == nil {
		return ErrChannelUnauthorized
	}
	return s.channelPolicy.CheckCommandIn(ctx, q, source, botID, sessionID)
}

func (s *Service) channelRoute(peer string) ChannelRoute {
	if s.channelPolicy.Route == nil {
		return ChannelRoute{}
	}
	return s.channelPolicy.Route(peer)
}

// UserOrigin reports whether a person on the web or a channel wrote the input.
func (s *Service) UserOrigin(origin string) bool {
	return origin == "web" || s.channelRoute(origin).User
}

func isChannelOrigin(origin string) bool {
	return strings.Contains(origin, ":")
}

type channelReceiptKey struct{}

// WithChannelReceipt carries the Unix millisecond time of a durable platform receipt, such as
// a verified webhook queue row, to the validated intake of that update.
func WithChannelReceipt(ctx context.Context, receivedAt int64) context.Context {
	return context.WithValue(ctx, channelReceiptKey{}, receivedAt)
}

// ChannelReceiptAt returns the durable receipt time from WithChannelReceipt, or zero.
func ChannelReceiptAt(ctx context.Context) int64 {
	at, _ := ctx.Value(channelReceiptKey{}).(int64)
	return at
}

// CheckBinding compares the receipt with the current slot, including switches back to the same Main.
func (a ChannelContext) CheckBinding(ctx context.Context, q *sqlc.Queries, owner, peer string) error {
	_, err := a.Binding(ctx, q, owner, peer)
	return err
}

// Binding returns the validated destination of this receipt.
func (a ChannelContext) Binding(ctx context.Context, q *sqlc.Queries, owner, peer string) (sqlc.GetChannelTargetRow, error) {
	platform, _, _ := strings.Cut(peer, ":")
	target, err := db.ChannelTarget(ctx, q, owner, platform)
	if err != nil {
		return target, err
	}
	// Legacy receipts and inputs before lazy Main creation have no target ID.
	legacy := a.TargetID == 0 && target.Version == 0
	if (a.OwnerID != "" && a.OwnerID != owner) || a.BindingVersion != target.Version || (!legacy && a.TargetID != target.TargetSessionID) {
		return target, ErrChannelUnauthorized
	}
	return target, nil
}

// ChannelCommandTarget keeps workflow ownership and button generation checks
// on the same Main for command execution and its reply.
func (s *Service) ChannelCommandTarget(ctx context.Context, owner, peer string, actor ChannelContext) (Session, error) {
	binding, err := actor.Binding(ctx, s.q, owner, peer)
	if err != nil {
		return Session{}, err
	}
	if binding.TargetSessionID == 0 {
		return s.Main(ctx, owner)
	}
	row, err := s.q.GetSession(ctx, binding.TargetSessionID)
	return Session{ID: row.ID, ChannelKey: row.ChannelKey, ExecutionID: row.ExecutionID.Int64}, err
}

// A quoted answer belongs to the child that asked. Its binding stays on Bot Main.
func (a ChannelContext) checkSession(ctx context.Context, q *sqlc.Queries, id int64) error {
	if a.TargetID == 0 || a.TargetID == id {
		return nil
	}
	conv, err := q.GetSession(ctx, id)
	if err != nil {
		return err
	}
	root, err := rootSession(ctx, q, conv)
	if err != nil {
		return err
	}
	if root.ID != a.TargetID || root.ChannelKey != MainKey || root.BotID != a.OwnerID {
		return ErrChannelUnauthorized
	}
	return nil
}

// CheckDelivery verifies both the selected Main and the original paired sender.
// The private chat address can differ from the sender's account address.
func (a ChannelContext) CheckDelivery(ctx context.Context, q *sqlc.Queries, owner, peer string) error {
	if err := a.CheckBinding(ctx, q, owner, peer); err != nil {
		return err
	}
	if a.SenderID != "" {
		platform, _, _ := strings.Cut(peer, ":")
		peer = platform + ":" + a.SenderID
	}
	paired, err := q.ChannelPaired(ctx, sqlc.ChannelPairedParams{BotID: owner, Peer: peer, AccountID: a.AccountID})
	if err != nil {
		return err
	}
	if !paired {
		return ErrChannelUnauthorized
	}
	return nil
}
