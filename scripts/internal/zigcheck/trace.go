package zigcheck

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"gust/internal/store"
)

type Event struct {
	Event, Key, Name, Command, Worker string
	Reason                            string
	ClientOnly                        string `json:"client_only"`
	Cached                            bool
	Discovered                        bool
	Lookups                           int64 `json:"result_lookups"`
	Fetches                           int64 `json:"result_fetches"`
	Misses                            int64 `json:"result_misses"`
	Found                             int64 `json:"result_hits"`
	Directory                         int64 `json:"directory_requests"`
	Sent                              int64 `json:"sent_bytes"`
	Received                          int64 `json:"received_bytes"`
	WireSent                          int64 `json:"wire_sent_bytes"`
	WireReceived                      int64 `json:"wire_received_bytes"`
	Duration                          int64 `json:"duration_ms"`
	Hits, Remote, Local, Pass         int
}

type Trace struct {
	Actions map[string]Event
	Retries []Event
	Passes  []Event
	Summary Event
	Script  *Event
}

func Parse(stderr []byte) (Trace, error) {
	result := Trace{Actions: map[string]Event{}}
	var hits, remote, local int
	for line := range bytes.SplitSeq(stderr, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if !bytes.HasPrefix(line, []byte("{")) {
			continue
		}
		var e Event
		if err := json.Unmarshal(line, &e); err != nil {
			if bytes.Contains(line, []byte(`"event"`)) {
				return result, fmt.Errorf("invalid event: %w", err)
			}
			continue
		}
		switch e.Event {
		case "script":
			if result.Script != nil {
				return result, errors.New("duplicate script")
			}
			result.Script = &e
		case "":
			continue
		case "summary":
			if result.Summary.Event != "" {
				return result, errors.New("duplicate summary")
			}
			result.Summary = e
		case "retry":
			result.Retries = append(result.Retries, e)
		case "pass":
			result.Passes = append(result.Passes, e)
		case "hit", "remote", "local":
			if !store.ValidHash(e.Key) || e.Name == "" || e.Command == "" || e.Duration < 0 {
				return result, errors.New("incomplete compile event")
			}
			if _, ok := result.Actions[e.Name]; ok {
				return result, fmt.Errorf("duplicate action %s", e.Name)
			}
			result.Actions[e.Name] = e
			switch e.Event {
			case "hit":
				hits++
			case "remote":
				remote++
			case "local":
				local++
			}
		default:
			return result, fmt.Errorf("unexpected event %q", e.Event)
		}
	}
	sum := result.Summary
	if sum.Event == "" || sum.Hits != hits || sum.Local != local || sum.Remote != remote || sum.Pass != len(result.Passes) {
		return result, errors.New("trace summary missing or inconsistent with individual actions")
	}
	return result, nil
}
