; One listener/route lifetime, counters initially zero and no overflow.
; The witness is any positive transfer. Its connection is counted before
; those bytes. Events are ordered by Go's sequentially consistent atomics.
(set-logic QF_LIA)
(declare-const countConnection Int)
(declare-const addBytes Int)
(declare-const readBytes Int)
(declare-const readConnections Int)
(assert (< countConnection addBytes))
(assert (< addBytes readBytes))
(assert (< readBytes readConnections))
; A zero total would require reading before this connection was counted.
(assert (< readConnections countConnection))
(check-sat)
