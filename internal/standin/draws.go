package standin

import (
	"fmt"
	"hash/fnv"
	mrand "math/rand/v2"
	"strings"
)

// callKey names one call of one request in its batch: the parts of the
// replay key header the call's random numbers are drawn from.
type callKey struct{ request, step, round, attempt string }

// splitKey separates a replay key header ("question=Q01; setting=...;
// step=draft; round=1; attempt=1; request=010") into the key recordings are
// looked up by (everything but request) and the call key. ok is false when
// the header has no request index.
func splitKey(header string) (lookup string, ck callKey, ok bool) {
	if header == "" {
		return "", callKey{}, false
	}
	var keep []string
	fields := map[string]string{}
	for _, p := range strings.Split(header, "; ") {
		k, v, _ := strings.Cut(p, "=")
		fields[k] = v
		if k != "request" {
			keep = append(keep, p)
		}
	}
	ck = callKey{request: fields["request"], step: fields["step"], round: fields["round"], attempt: fields["attempt"]}
	return strings.Join(keep, "; "), ck, ck.request != ""
}

// draws are one call's random numbers, all drawn up front in a fixed order,
// whichever of them the call ends up using.
type draws struct{ delay, err, drop, slow, queue, resid, rate, pool float64 }

// drawsFor gives a call with a request index its own numbers, from a hash
// of (seed, request, step, round, attempt): the same call gets the same
// faults and timing samples in any run, whatever was called before it or
// alongside it. A call without one (the probe's) draws from the server's
// shared stream, in call order.
func (s *Server) drawsFor(ck callKey, ok bool) draws {
	next := s.rand
	if ok {
		h := fnv.New64a()
		fmt.Fprintf(h, "%d|%s|%s|%s|%s", s.seed, ck.request, ck.step, ck.round, ck.attempt)
		v := h.Sum64()
		next = mrand.New(mrand.NewPCG(v, 0x57a9d1)).Float64
	}
	return draws{delay: next(), err: next(), drop: next(), slow: next(), queue: next(), resid: next(), rate: next(), pool: next()}
}
