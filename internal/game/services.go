package game

import (
	"context"
	"errors"
	"time"

	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

// Services are scoped to the listener's title. Standalone test accounts can
// use in-memory profiles and empty rankings without a database.
type Services struct {
	Profiles ProfileStore
	Social   SocialStore
	Rankings RankingsStore
	Mailbox  MailboxStore
	Feedback FeedbackStore
}

type OpponentFeedback struct {
	ReporterID uint64
	OpponentID uint64
	Sentiment  uint8
	Detail     uint8
}

type FeedbackStore interface {
	SaveOpponentFeedback(context.Context, OpponentFeedback) error
}

type Friend struct {
	Player   vc.Player
	Proposer uint64
	Accepted bool
}

type FriendAction uint8

const (
	ProposeFriend FriendAction = iota
	DeclineFriend
	AcceptFriend
	RemoveFriend
	BlockFriend
)

var ErrSocialRejected = errors.New("friend action unavailable")

type SocialStore interface {
	ResolvePlayer(context.Context, string) (vc.Player, error)
	Friends(context.Context, uint64) ([]Friend, error)
	ChangeFriend(context.Context, uint64, uint64, FriendAction) (player vc.Player, changed bool, err error)
	CanContact(context.Context, uint64, uint64, bool) (bool, error)
	Mutes(context.Context, uint64) ([]uint64, error)
	SetMute(context.Context, uint64, uint64, bool) error
}

type RankedMatch struct {
	ID      [16]byte
	WireID  uint64
	Players [2]uint64
}

type ReportKind int16

const (
	UnregisterReport ReportKind = iota + 1
	CompletionReport
	RecordSnapshot
)

type MatchReport struct {
	PlayerID uint64
	Kind     ReportKind
	Body     []byte
}

type RankedResult struct {
	Winner    uint64
	Scope     uint32
	Deltas    []vc.RecordRow
	Snapshots []vc.RecordRow
}

type Standing struct {
	Player vc.Player
	Wins   uint32
	Losses uint32
}

type RankedHistory struct {
	Opponent string
	PlayedAt time.Time
}

type RankingsStore interface {
	// RecordReport serializes updates for a match and projects its result once.
	RecordReport(context.Context, RankedMatch, MatchReport, func([]MatchReport) *RankedResult) error
	ReadRecords(context.Context, []vc.RecordRow) error
	Standings(context.Context, []uint64) (map[uint64]Standing, error)
	History(context.Context, uint64, int) ([]RankedHistory, error)
	Leaderboard(context.Context, uint32, uint64, int, int) (uint32, []Standing, error)
}

// FriendMessage carries an inbox header. The body is read separately when the
// recipient opens the message, which is when the store records it as read.
type FriendMessage struct {
	ID        uint32
	Sender    vc.Player
	Recipient uint64
	Lobby     bool
	Size      uint16
	SentAt    time.Time
	Read      bool
}

type MailboxStore interface {
	SendFriendMessages(context.Context, vc.Player, []uint64, bool, []byte) ([]FriendMessage, error)
	FriendInbox(context.Context, uint64) ([]FriendMessage, error)
	ReadFriendMessage(context.Context, uint64, uint32) ([]byte, error)
	DeleteFriendMessage(context.Context, uint64, uint32, uint64) error
}
