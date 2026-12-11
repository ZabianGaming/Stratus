// Package journal is the agent's durable recovery log (ADR-0006): worker
// starts, exits, restarts, circuit-breaker trips and auth state changes. It
// uses bbolt (pure Go, MIT, already in the fork's dependency tree) instead of
// SQLite, so the agent builds without cgo (ADR-0011).
package journal

import (
	"encoding/binary"
	"encoding/json"
	"time"

	bolt "go.etcd.io/bbolt"
)

var bucket = []byte("events")

type Event struct {
	Time    time.Time `json:"t"`
	Kind    string    `json:"k"`
	Subject string    `json:"s,omitempty"`
	Detail  string    `json:"d,omitempty"`
}

type Journal struct {
	db  *bolt.DB
	max int
}

// Open fails within 2 s if another process holds the database.
func Open(path string) (*Journal, error) {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 2 * time.Second})
	if err != nil {
		return nil, err
	}
	err = db.Update(func(tx *bolt.Tx) error {
		_, err := tx.CreateBucketIfNotExists(bucket)
		return err
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Journal{db: db, max: 5000}, nil
}

func (j *Journal) Close() error { return j.db.Close() }

// Append stores e and trims the oldest events beyond the bound.
func (j *Journal) Append(e Event) error {
	v, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return j.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucket)
		seq, _ := b.NextSequence()
		var k [8]byte
		binary.BigEndian.PutUint64(k[:], seq)
		if err := b.Put(k[:], v); err != nil {
			return err
		}
		c := b.Cursor()
		for n := b.Stats().KeyN + 1 - j.max; n > 0; n-- {
			k, _ := c.First()
			if k == nil {
				break
			}
			if err := c.Delete(); err != nil {
				return err
			}
		}
		return nil
	})
}

// Recent returns up to n events, newest first.
func (j *Journal) Recent(n int) ([]Event, error) {
	var out []Event
	err := j.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket(bucket).Cursor()
		for k, v := c.Last(); k != nil && len(out) < n; k, v = c.Prev() {
			var e Event
			if err := json.Unmarshal(v, &e); err != nil {
				return err
			}
			out = append(out, e)
		}
		return nil
	})
	return out, err
}
