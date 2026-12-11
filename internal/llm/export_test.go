package llm

import "time"

// SetAging changes how long a call waits before it moves up a priority class, for tests.
func (g *SharedGate) SetAging(d time.Duration) { g.aging = d }
