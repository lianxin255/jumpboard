; routeFor ranks a path miss -1, a path-only match 0, and a host+path
; match 1+prefix length. Equal ranks keep the earlier route. Lengths are
; byte counts. pathMatches and hostMatches supply the two predicates.
(set-logic QF_LIA)
(declare-const pathOK Bool)
(declare-const hostOK Bool)
(declare-const len Int)
(declare-const bound Int)
(assert (and (<= 0 len) (<= 1 bound) (=> pathOK (<= len bound))))
(define-fun rank () Int
  (ite pathOK (ite hostOK (+ 1 len) 0) (- 1)))

; After any prefix of the table, best is the longest host+path match
; (length -1 when absent). fallback is the FIRST path match, or -1.
(declare-const i Int)
(declare-const best Int)
(declare-const bestIndex Int)
(declare-const fallback Int)
(assert (and (<= 0 i) (<= (- 1) best) (<= best bound)
             (<= (- 1) fallback) (< fallback i)
             (<= (- 1) bestIndex) (< bestIndex i)
             (= (= best (- 1)) (= bestIndex (- 1)))
             (=> (>= best 0) (>= fallback 0))))
(define-fun winner () Int (ite (>= best 0) bestIndex fallback))
(define-fun oldRank () Int (ite (>= best 0) (+ 1 best) (ite (>= fallback 0) 0 (- 1))))
(define-fun replaceBest () Bool (and pathOK hostOK (> len best)))
(define-fun nextBest () Int (ite replaceBest i bestIndex))
(define-fun nextFallback () Int (ite (and pathOK (= fallback (- 1))) i fallback))
(define-fun nextWinner () Int (ite (>= nextBest 0) nextBest nextFallback))
(define-fun nextLength () Int (ite replaceBest len best))
(define-fun nextRank () Int
  (ite (>= nextBest 0) (+ 1 nextLength) (ite (>= nextFallback 0) 0 (- 1))))

; Empty table returns no route.
(push)
(assert (= i 0))
(assert (not (= winner (- 1))))
(check-sat)
(pop)
; Induction: appending one route implements a stable maximum of ranks.
; The fallback scan observes the same first match whether run separately
; after the host scan or tracked alongside it.
(push)
(assert (not (and (= nextWinner (ite (> rank oldRank) i winner))
                  (= nextRank (ite (> rank oldRank) rank oldRank)))))
(check-sat)
(pop)
; After reaching the bound, every subsequent record loses or ties. By
; the induction step, consuming any remaining suffix preserves the winner.
(push)
(assert (= best bound))
(assert (not (= nextWinner winner)))
(check-sat)
(pop)
