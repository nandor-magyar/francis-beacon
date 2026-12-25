package presence

import (
	"context"
	"errors"
	"slices"
	"time"
)

type State string

const (
	Present State = "present"
	Away    State = "away"
	Unknown State = "unknown"
)

func (s State) Valid() bool {
	return s == Present || s == Away || s == Unknown
}

type Status struct {
	State State     `json:"state"`
	Score *int      `json:"score"`
	Since time.Time `json:"since"`

	Observed time.Time `json:"-"`
}

type Kind int

const (
	Measured Kind = iota
	Unreachable
	Faulty
)

type Observation struct {
	Kind  Kind
	Score int
}

type Sensor interface {
	Run(ctx context.Context, emit func(Observation)) error
}

type Config struct {
	Near       int
	Far        int
	NearDwell  time.Duration
	FarDwell   time.Duration
	AwayExpiry time.Duration
}

var DefaultConfig = Config{
	Near:       32,
	Far:        35,
	NearDwell:  5 * time.Second,
	FarDwell:   20 * time.Second,
	AwayExpiry: 10 * time.Minute,
}

func (c Config) Validate() error {
	if c.Near >= c.Far {
		return errors.New("the near score must be lower than the far score")
	}
	if c.NearDwell < 0 || c.FarDwell < 0 || c.AwayExpiry <= 0 {
		return errors.New("dwell times must not be negative and the away expiry must be positive")
	}
	return nil
}

const windowSize = 3

type Window []int

func (w *Window) Add(score int) int {
	*w = append(*w, score)
	if len(*w) > windowSize {
		*w = slices.Delete(*w, 0, len(*w)-windowSize)
	}
	return w.median()
}

func (w Window) median() int {
	sorted := slices.Sorted(slices.Values(w))
	return sorted[len(sorted)/2]
}
