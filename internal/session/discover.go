package session

import (
	"github.com/hangarbay/chunk/internal/store"
	"net"
	"strings"
	"time"
)

// ProbeTimeout bounds the connect check that proves a row is live.
const ProbeTimeout = 300 * time.Millisecond

// Live reports whether a recorded socket still accepts a connection.
func Live(socket string) bool {
	conn, err := net.DialTimeout("unix", socket, ProbeTimeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// Candidate is one discovered live session paired with its handshake view.
type Candidate struct {
	Row  store.SessionRow
	Role string
}

// Discover lists live session rows for exactly one repository root, probing
// each recorded socket and pruning dead rows through the store during the
// same pass. An empty repoRoot lists every live row.
func Discover(st *store.Store, repoRoot string) ([]Candidate, error) {
	if st == nil {
		return nil, newOpError(ErrUnwritable, "no session store opened")
	}
	rows, err := st.FetchSessions(repoRoot, "")
	if err != nil {
		return nil, err
	}
	var live []Candidate
	var dead []string
	for _, row := range rows {
		if Live(row.Socket) {
			live = append(live, Candidate{Row: row})
			continue
		}
		dead = append(dead, row.ID)
	}
	if len(dead) > 0 {
		if err := st.PruneStale(dead); err != nil {
			return live, err
		}
	}
	return live, nil
}

// Resolve picks the single session a bridge should bind: an explicit id
// wins, otherwise the working-directory match must name exactly one live
// row. It returns the named error kinds on zero or many matches.
func Resolve(live []Candidate, sessionID string) (Candidate, error) {
	if sessionID != "" {
		for _, candidate := range live {
			if candidate.Row.ID == sessionID {
				return candidate, nil
			}
		}
		return Candidate{}, newOpError(ErrUnknownSession, "no live session %s", sessionID)
	}
	switch len(live) {
	case 0:
		return Candidate{}, newOpError(ErrUnknownSession, "no live session for this repository")
	case 1:
		return live[0], nil
	default:
		ids := ""
		for _, candidate := range live {
			if ids != "" {
				ids += ","
			}
			ids += candidate.Row.ID
		}
		return Candidate{}, newOpError(ErrAmbiguous, "live sessions: %s", ids)
	}
}

// CandidateLite is the content-free session projection returned to agents:
// identity and lifecycle only, never patch or note data.
type CandidateLite struct {
	ID          string `json:"id"`
	RepoRoot    string `json:"repo_root"`
	SessionPath string `json:"session_path"`
	State       string `json:"state"`
	Epoch       int    `json:"epoch"`
	WriterPID   int    `json:"writer_pid,omitempty"`
	Build       string `json:"build"`
}

// ListLive returns ids of live sessions for an exact repository root, or —
// when the root matches nothing — sessions under the given directory
// subtree, pruning dead rows en route.
func ListLive(st *store.Store, repoRoot, dir string) ([]string, error) {
	candidates, err := Discover(st, repoRoot)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 && dir != "" {
		all, err := Discover(st, "")
		if err != nil {
			return nil, err
		}
		for _, candidate := range all {
			if strings.HasPrefix(candidate.Row.RepoRoot, dir+"/") || candidate.Row.RepoRoot == dir {
				candidates = append(candidates, candidate)
			}
		}
	}
	ids := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		ids = append(ids, candidate.Row.ID)
	}
	return ids, nil
}
