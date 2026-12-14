; Model a Go range over an immutable string as successive decoded units
; of width 1..4 bytes (invalid encodings consume one). Indices and lengths
; are mathematical integers. This models decoded prefix size, not elapsed time.
(set-logic QF_LIA)
(declare-const count Int)
(declare-const offset Int)
(declare-const width Int)
(declare-const limit Int)
(declare-const size Int)
(define-fun bounded ((k Int) (p Int)) Bool (and (>= k 0) (<= k p) (<= p (* 4 k))))
(push)
(assert (not (bounded 0 0)))
(check-sat)
(pop)
(assert (bounded count offset))
(assert (and (>= width 1) (<= width 4)))
(push)
(assert (not (bounded (+ count 1) (+ offset width))))
(check-sat)
(pop)

; At EOF, a byte length at most limit cannot require truncation.
(push)
(assert (= offset size))
(assert (<= size limit))
(assert (> count limit))
(check-sat)
(pop)

; At the cut, validate/copy no more than four bytes per retained rune.
; The range loop examines at most one further unit to establish non-EOF.
(push)
(assert (and (= count limit) (< offset size)))
(assert (or (> offset (* 4 limit)) (> (+ offset width) (+ (* 4 limit) 4))))
(check-sat)
(pop)
