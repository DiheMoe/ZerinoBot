package main

import (
	"expvar"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
)

func logEvents(next zerino.Handler) zerino.Handler {
	return func(c *zerino.Ctx) error {
		start := time.Now()
		err := next(c)
		c.Logger().InfoContext(c, "event handled", "route", c.Route().Patterns, "duration", time.Since(start), "err", err)
		return err
	}
}

var (
	eventsTotal = expvar.NewMap("zerino_events_total")
	errorsTotal = expvar.NewMap("zerino_errors_total")
)

func countEvents(next zerino.Handler) zerino.Handler {
	return func(c *zerino.Ctx) error {
		typ := c.Event().Type()
		eventsTotal.Add(typ, 1)
		err := next(c)
		if err != nil {
			errorsTotal.Add(typ, 1)
		}
		return err
	}
}
