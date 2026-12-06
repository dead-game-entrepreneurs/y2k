package nba2k12

import (
	"log/slog"
	"sync"
	"time"
)

// Adaptive relay: players are introduced with each other's real addresses
// first. A direct introduction that does not reach a match, because the
// player searches or challenges again without ever setting the in-match
// presence bit, marks that pair for the relay. A player who fails with
// several opponents is relayed with everyone for a while.
const (
	directAttemptMin    = 3 * time.Second  // probes need a moment before a retry means failure
	directAttemptWindow = 90 * time.Second // a retry after this is a new attempt, not a failure
	relayPairTTL        = time.Hour
	relayPlayerFailures = 2 // distinct opponents before relaying a player with everyone
)

type relayPolicy struct {
	forced bool

	mu       sync.Mutex
	pairs    map[[2]uint64]time.Time    // relayed until
	players  map[uint64]time.Time       // relayed with everyone until
	failures map[uint64]map[uint64]bool // distinct failed opponents per player
	attempts map[uint64]directAttempt   // pending direct introductions per player
	now      func() time.Time           // replaced in tests
	swept    time.Time
	log      *slog.Logger
}

type directAttempt struct {
	at    time.Time
	peers map[uint64]bool
}

func newRelayPolicy(forced bool, log *slog.Logger) *relayPolicy {
	return &relayPolicy{
		forced:   forced,
		pairs:    make(map[[2]uint64]time.Time),
		players:  make(map[uint64]time.Time),
		failures: make(map[uint64]map[uint64]bool),
		attempts: make(map[uint64]directAttempt),
		now:      time.Now,
		log:      log,
	}
}

// relayed reports whether the pair should be introduced through the relay.
func (p *relayPolicy) relayed(a, b uint64) bool {
	if p.forced {
		return true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	for _, until := range []time.Time{p.pairs[linkKey(a, b)], p.players[a], p.players[b]} {
		if until.After(now) {
			return true
		}
	}
	return false
}

// direct records a direct introduction between two players.
func (p *relayPolicy) direct(a, b uint64) {
	if p.forced {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	if now.Sub(p.swept) > 10*time.Minute {
		p.sweepLocked(now)
	}
	for _, pair := range [][2]uint64{{a, b}, {b, a}} {
		attempt := p.attempts[pair[0]]
		if attempt.peers == nil || now.Sub(attempt.at) > directAttemptWindow {
			attempt = directAttempt{peers: make(map[uint64]bool)}
		}
		attempt.at = now
		attempt.peers[pair[1]] = true
		p.attempts[pair[0]] = attempt
	}
}

// retry runs when a player starts another search or challenge. A pending
// direct attempt that never reached a match failed.
func (p *relayPolicy) retry(player uint64) {
	if p.forced {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	attempt, ok := p.attempts[player]
	if !ok {
		return
	}
	age := p.now().Sub(attempt.at)
	if age < directAttemptMin {
		return
	}
	delete(p.attempts, player)
	if age > directAttemptWindow {
		return
	}
	now := p.now()
	for peer := range attempt.peers {
		p.pairs[linkKey(player, peer)] = now.Add(relayPairTTL)
		if pending, ok := p.attempts[peer]; ok {
			delete(pending.peers, player)
		}
		for _, side := range [][2]uint64{{player, peer}, {peer, player}} {
			seen := p.failures[side[0]]
			if seen == nil {
				seen = make(map[uint64]bool)
				p.failures[side[0]] = seen
			}
			seen[side[1]] = true
			if len(seen) >= relayPlayerFailures && !p.players[side[0]].After(now) {
				p.players[side[0]] = now.Add(relayPairTTL)
				p.log.Info("relaying player with everyone", "player", side[0], "failed_peers", len(seen))
			}
		}
		p.log.Info("direct connection failed, relaying pair", "players", []uint64{player, peer},
			"after", age.Round(time.Second).String())
	}
}

// playing clears a player's pending attempt once a match starts.
func (p *relayPolicy) playing(player uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if attempt, ok := p.attempts[player]; ok {
		for peer := range attempt.peers {
			delete(p.attempts, peer)
		}
		delete(p.attempts, player)
	}
}

// sweepLocked drops expired marks.
func (p *relayPolicy) sweepLocked(now time.Time) {
	p.swept = now
	for key, until := range p.pairs {
		if !until.After(now) {
			delete(p.pairs, key)
		}
	}
	for player, until := range p.players {
		if !until.After(now) {
			delete(p.players, player)
		}
	}
	for player, seen := range p.failures {
		for peer := range seen {
			if !p.pairs[linkKey(player, peer)].After(now) {
				delete(seen, peer)
			}
		}
		if len(seen) == 0 {
			delete(p.failures, player)
		}
	}
	for player, attempt := range p.attempts {
		if now.Sub(attempt.at) > directAttemptWindow {
			delete(p.attempts, player)
		}
	}
}
