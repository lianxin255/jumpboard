; One listener lifetime. No overflow or reset. Each admission increments total
; before active, and each counted active connection can close only once.
(set-logic QF_LIA)
(declare-const total Int)
(declare-const active Int)
(declare-const pending Int)
; pending counts admissions between the two increments.
(define-fun valid ((t Int) (a Int) (p Int)) Bool
  (and (>= a 0) (>= p 0) (<= (+ a p) t)))
(push)
(assert (not (valid 0 0 0)))
(check-sat)
(pop)
(assert (valid total active pending))
; All possible writer steps preserve the bound and never decrease total.
(push)
(assert (or (not (valid (+ total 1) active (+ pending 1)))
            (and (> pending 0) (not (valid total (+ active 1) (- pending 1))))
            (and (> active 0) (not (valid total (- active 1) pending)))))
(check-sat)
(pop)
; active was sampled in this state. Any later total is at least this total,
; even when arbitrarily many connections arrive or leave between the reads.
(declare-const laterTotal Int)
(assert (>= laterTotal total))
(assert (> active laterTotal))
(check-sat)
