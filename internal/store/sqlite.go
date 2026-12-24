package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// RunRecord represents the persisted state of an orchestrator run in SQLite.
type RunRecord struct {
	RunID        string  `json:"run_id"`
	Prompt       string  `json:"prompt"`
	Status       string  `json:"status"`        // RUNNING | NEEDS_HUMAN | APPROVED | REJECTED | FAILED | COMPLETED
	CurrentState string  `json:"current_state"` // FSM state name
	Retries      int     `json:"retries"`
	TotalTokens  int     `json:"total_tokens"`
	TotalCostUSD float64 `json:"total_cost_usd"`
	WorkspaceDir string  `json:"workspace_dir"`
	ErrorMsg     string  `json:"error_msg"`
	CreatedAt    string  `json:"created_at"`
	UpdatedAt    string  `json:"updated_at"`
}

// TransitionRecord represents a persisted FSM state transition.
type TransitionRecord struct {
	RunID     string `json:"run_id"`
	FromState string `json:"from_state"`
	ToState   string `json:"to_state"`
	Reason    string `json:"reason"`
	Timestamp string `json:"timestamp"`
}

// Store defines the persistence interface for runs, transitions, artifacts, events, and approvals.
type Store interface {
	CreateRun(r RunRecord) error
	UpdateRun(r RunRecord) error
	GetRun(runID string) (RunRecord, error)
	ListRuns() ([]RunRecord, error)
	ListTransitions(runID string) ([]TransitionRecord, error)
	ListEvents(runID string) ([]TraceEvent, error)
	RecordTransition(runID, fromState, toState, reason string) error
	SaveArtifact(runID, kind, payloadJSON string) error
	GetArtifact(runID, kind string) (string, error)
	RecordEvent(ev TraceEvent) error
	RecordApproval(runID, decision, reviewer, note string) error
}

// SQLiteStore persists orchestrator state to a real SQLite database file using python3's built-in sqlite3,
// avoiding CGO and external Go module dependencies.
type SQLiteStore struct {
	dbPath string
}

// NewSQLiteStore initializes the SQLite database and creates tables if they do not exist.
func NewSQLiteStore(dbPath string) (*SQLiteStore, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("mkdir db dir: %w", err)
	}
	s := &SQLiteStore{dbPath: dbPath}
	if err := s.initSchema(); err != nil {
		return nil, err
	}
	return s, nil
}

const pySQLiteHelper = `
import json, sqlite3, sys

db_path = sys.argv[1]
op = sys.argv[2]
payload = json.loads(sys.stdin.read() or "{}")

conn = sqlite3.connect(db_path)
conn.row_factory = sqlite3.Row
cur = conn.cursor()

if op == "init":
    cur.executescript("""
    CREATE TABLE IF NOT EXISTS runs (
        run_id TEXT PRIMARY KEY,
        prompt TEXT NOT NULL,
        status TEXT NOT NULL,
        current_state TEXT NOT NULL,
        retries INTEGER NOT NULL DEFAULT 0,
        total_tokens INTEGER NOT NULL DEFAULT 0,
        total_cost_usd REAL NOT NULL DEFAULT 0.0,
        workspace_dir TEXT NOT NULL,
        error_msg TEXT NOT NULL DEFAULT '',
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS transitions (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        run_id TEXT NOT NULL,
        from_state TEXT NOT NULL,
        to_state TEXT NOT NULL,
        reason TEXT NOT NULL,
        timestamp TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS artifacts (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        run_id TEXT NOT NULL,
        kind TEXT NOT NULL,
        payload_json TEXT NOT NULL,
        created_at TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS events (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        run_id TEXT NOT NULL,
        event_type TEXT NOT NULL,
        agent_role TEXT NOT NULL,
        prompt_hash TEXT NOT NULL,
        response_hash TEXT NOT NULL,
        command TEXT NOT NULL,
        exit_code INTEGER NOT NULL,
        latency_ms INTEGER NOT NULL,
        tokens INTEGER NOT NULL,
        cost_usd REAL NOT NULL,
        reason TEXT NOT NULL,
        timestamp TEXT NOT NULL
    );
    CREATE TABLE IF NOT EXISTS approvals (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        run_id TEXT NOT NULL,
        decision TEXT NOT NULL,
        reviewer TEXT NOT NULL,
        note TEXT NOT NULL,
        timestamp TEXT NOT NULL
    );
    """)
    conn.commit()
    print("{}")
elif op == "create_run":
    cur.execute(
        "INSERT INTO runs (run_id, prompt, status, current_state, retries, total_tokens, total_cost_usd, workspace_dir, error_msg, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
        (payload["run_id"], payload["prompt"], payload["status"], payload["current_state"], payload["retries"], payload["total_tokens"], payload["total_cost_usd"], payload["workspace_dir"], payload["error_msg"], payload["created_at"], payload["updated_at"])
    )
    conn.commit()
    print("{}")
elif op == "update_run":
    cur.execute(
        "UPDATE runs SET status=?, current_state=?, retries=?, total_tokens=?, total_cost_usd=?, error_msg=?, updated_at=? WHERE run_id=?",
        (payload["status"], payload["current_state"], payload["retries"], payload["total_tokens"], payload["total_cost_usd"], payload["error_msg"], payload["updated_at"], payload["run_id"])
    )
    conn.commit()
    print("{}")
elif op == "get_run":
    cur.execute("SELECT * FROM runs WHERE run_id=?", (payload["run_id"],))
    row = cur.fetchone()
    if row is None:
        sys.stderr.write("not found")
        sys.exit(2)
    print(json.dumps(dict(row)))
elif op == "list_runs":
    cur.execute("SELECT * FROM runs ORDER BY created_at DESC LIMIT 100")
    print(json.dumps([dict(r) for r in cur.fetchall()]))
elif op == "list_events":
    cur.execute("SELECT run_id, event_type, agent_role, prompt_hash, response_hash, command, exit_code, latency_ms, tokens, cost_usd, reason, timestamp FROM events WHERE run_id=? ORDER BY id ASC", (payload["run_id"],))
    print(json.dumps([dict(r) for r in cur.fetchall()]))
elif op == "record_transition":
    cur.execute(
        "INSERT INTO transitions (run_id, from_state, to_state, reason, timestamp) VALUES (?, ?, ?, ?, ?)",
        (payload["run_id"], payload["from_state"], payload["to_state"], payload["reason"], payload["timestamp"])
    )
    conn.commit()
    print("{}")
elif op == "list_transitions":
    cur.execute("SELECT run_id, from_state, to_state, reason, timestamp FROM transitions WHERE run_id=? ORDER BY id ASC", (payload["run_id"],))
    rows = [dict(r) for r in cur.fetchall()]
    print(json.dumps(rows))
elif op == "save_artifact":
    cur.execute(
        "INSERT INTO artifacts (run_id, kind, payload_json, created_at) VALUES (?, ?, ?, ?)",
        (payload["run_id"], payload["kind"], payload["payload_json"], payload["created_at"])
    )
    conn.commit()
    print("{}")
elif op == "get_artifact":
    cur.execute("SELECT payload_json FROM artifacts WHERE run_id=? AND kind=? ORDER BY id DESC LIMIT 1", (payload["run_id"], payload["kind"]))
    row = cur.fetchone()
    if row is None:
        sys.stderr.write("not found")
        sys.exit(2)
    print(json.dumps({"payload_json": row["payload_json"]}))
elif op == "record_event":
    cur.execute(
        "INSERT INTO events (run_id, event_type, agent_role, prompt_hash, response_hash, command, exit_code, latency_ms, tokens, cost_usd, reason, timestamp) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
        (payload["run_id"], payload["event_type"], payload.get("agent_role", ""), payload.get("prompt_hash", ""), payload.get("response_hash", ""), payload.get("command", ""), payload.get("exit_code", 0), payload.get("latency_ms", 0), payload.get("tokens", 0), payload.get("cost_usd", 0.0), payload.get("reason", ""), payload["timestamp"])
    )
    conn.commit()
    print("{}")
elif op == "record_approval":
    cur.execute(
        "INSERT INTO approvals (run_id, decision, reviewer, note, timestamp) VALUES (?, ?, ?, ?, ?)",
        (payload["run_id"], payload["decision"], payload["reviewer"], payload["note"], payload["timestamp"])
    )
    conn.commit()
    print("{}")
else:
    sys.stderr.write("unknown op: " + op)
    sys.exit(1)
`

func (s *SQLiteStore) runOp(op string, payload any, out any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal sqlite payload: %w", err)
	}
	cmd := exec.Command("python3", "-c", pySQLiteHelper, s.dbPath, op)
	cmd.Stdin = bytes.NewReader(data)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("sqlite op %s failed: %v (%s)", op, err, stderr.String())
	}
	if out != nil {
		if err := json.Unmarshal(stdout.Bytes(), out); err != nil {
			return fmt.Errorf("decode sqlite output for %s: %w", op, err)
		}
	}
	return nil
}

func (s *SQLiteStore) initSchema() error {
	return s.runOp("init", map[string]any{}, nil)
}

func (s *SQLiteStore) CreateRun(r RunRecord) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if r.CreatedAt == "" {
		r.CreatedAt = now
	}
	if r.UpdatedAt == "" {
		r.UpdatedAt = now
	}
	return s.runOp("create_run", r, nil)
}

func (s *SQLiteStore) UpdateRun(r RunRecord) error {
	r.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	return s.runOp("update_run", r, nil)
}

func (s *SQLiteStore) GetRun(runID string) (RunRecord, error) {
	var out RunRecord
	err := s.runOp("get_run", map[string]string{"run_id": runID}, &out)
	return out, err
}

func (s *SQLiteStore) ListRuns() ([]RunRecord, error) {
	var out []RunRecord
	err := s.runOp("list_runs", map[string]any{}, &out)
	return out, err
}

func (s *SQLiteStore) ListEvents(runID string) ([]TraceEvent, error) {
	var out []TraceEvent
	err := s.runOp("list_events", map[string]string{"run_id": runID}, &out)
	return out, err
}

func (s *SQLiteStore) RecordTransition(runID, fromState, toState, reason string) error {
	return s.runOp("record_transition", TransitionRecord{
		RunID:     runID,
		FromState: fromState,
		ToState:   toState,
		Reason:    reason,
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
	}, nil)
}

func (s *SQLiteStore) ListTransitions(runID string) ([]TransitionRecord, error) {
	var out []TransitionRecord
	err := s.runOp("list_transitions", map[string]string{"run_id": runID}, &out)
	return out, err
}

func (s *SQLiteStore) SaveArtifact(runID, kind, payloadJSON string) error {
	return s.runOp("save_artifact", map[string]string{
		"run_id":       runID,
		"kind":         kind,
		"payload_json": payloadJSON,
		"created_at":   time.Now().UTC().Format(time.RFC3339Nano),
	}, nil)
}

func (s *SQLiteStore) GetArtifact(runID, kind string) (string, error) {
	var res struct {
		PayloadJSON string `json:"payload_json"`
	}
	if err := s.runOp("get_artifact", map[string]string{"run_id": runID, "kind": kind}, &res); err != nil {
		return "", err
	}
	return res.PayloadJSON, nil
}

func (s *SQLiteStore) RecordEvent(ev TraceEvent) error {
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	return s.runOp("record_event", ev, nil)
}

func (s *SQLiteStore) RecordApproval(runID, decision, reviewer, note string) error {
	return s.runOp("record_approval", map[string]string{
		"run_id":    runID,
		"decision":  decision,
		"reviewer":  reviewer,
		"note":      note,
		"timestamp": time.Now().UTC().Format(time.RFC3339Nano),
	}, nil)
}
