; n is the byte length of one maximal LF run between visible characters.
; Each non-overlapping triple replaced by ReplaceAll removes one byte.
(set-logic QF_LIA)
(declare-const n Int)
(assert (>= n 0))
(define-fun step ((k Int)) Int (- k (div k 3)))
(define-fun kept ((k Int)) Int (ite (< k 3) k 2))
; A run with a triple strictly shrinks and stays nonnegative, so iteration terminates.
(push)
(assert (and (>= n 3) (or (< (step n) 0) (>= (step n) n))))
(check-sat)
(pop)
; Every replacement pass preserves the length emitted by the single-pass renderer.
(push)
(assert (distinct (kept (step n)) (kept n)))
(check-sat)
(pop)
; At termination the remaining run has exactly that length.
(assert (< n 3))
(assert (distinct n (kept n)))
(check-sat)
