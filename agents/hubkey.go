package agents

import (
	"context"
	"time"

	"github.com/filebrowser/filebrowser/v2/agents/hubpb"
)

// HubRotation is the state of an fbhub key rotation (P5). After a begin,
// HubPin is the key still served and NextHubPin the one agents are told
// to trust; Unacked are the active agents that haven't recorded it yet.
// After a finish, HubPin is the new key and Unacked the agents left
// behind (they must re-enroll).
type HubRotation struct {
	HubPin     string   `json:"hubPin"`
	NextHubPin string   `json:"nextHubPin,omitempty"`
	Unacked    []string `json:"unackedAgents"`
	// B5: begin only. Agents trust the next key only once an offline
	// rotation key signs Statement (fbhub rotate-hub begin --rotation-key).
	Authorized bool   `json:"authorized"`
	Statement  string `json:"statement,omitempty"`
}

// maxNames caps the agent names taken from one fbhub answer (display only).
const maxNames = 1000

// hubRotationTimeout covers fbhub announcing the key to every connected
// agent, one bounded round trip each.
const hubRotationTimeout = 2 * time.Minute

func names(in []string) ([]string, error) {
	if len(in) > maxNames {
		return nil, errBadAnswer
	}
	out := make([]string, 0, len(in))
	for _, n := range in {
		if n == "" || len(n) > 256 {
			return nil, errBadAnswer
		}
		out = append(out, n)
	}
	return out, nil
}

func hubRotation(r *hubpb.HubRotationResponse, finish bool) (*HubRotation, error) {
	if !ValidPin(r.GetHubPin()) || (finish != (r.GetNextHubPin() == "")) {
		return nil, errBadAnswer
	}
	if !finish && !ValidPin(r.GetNextHubPin()) {
		return nil, errBadAnswer
	}
	un, err := names(r.GetUnackedAgents())
	if err != nil {
		return nil, err
	}
	if len(r.GetStatement()) > 512 {
		return nil, errBadAnswer
	}
	return &HubRotation{
		HubPin: r.GetHubPin(), NextHubPin: r.GetNextHubPin(), Unacked: un,
		Authorized: r.GetAuthorized(), Statement: r.GetStatement(),
	}, nil
}

// BeginHubRotation starts rotating fbhub's own key, or reports the one in
// progress.
func (c *Client) BeginHubRotation(ctx context.Context) (*HubRotation, error) {
	ctx, cancel := bounded(ctx, hubRotationTimeout)
	defer cancel()
	r, err := c.hub.BeginHubRotation(ctx, &hubpb.BeginHubRotationRequest{})
	if err != nil {
		return nil, classify(err)
	}
	return hubRotation(r, false)
}

// FinishHubRotation switches fbhub to its next key. Without force it is
// refused (KindConflict) while active agents haven't recorded the key.
func (c *Client) FinishHubRotation(ctx context.Context, force bool) (*HubRotation, error) {
	ctx, cancel := bounded(ctx, hubRotationTimeout)
	defer cancel()
	r, err := c.hub.FinishHubRotation(ctx, &hubpb.FinishHubRotationRequest{Force: force})
	if err != nil {
		return nil, classify(err)
	}
	return hubRotation(r, true)
}
