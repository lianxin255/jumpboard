; ASCII digits after trimming. The loop exits on an invalid rune or once
; the accumulator exceeds one million. Int denotes mathematical integers.
(set-logic QF_LIA)
(define-fun live ((n Int)) Bool (and (<= 0 n) (<= n 1000000)))
(declare-const n Int)
(declare-const digit Int)
(define-fun next () Int (+ (* 10 n) digit))
(push)
(assert (not (live 0)))
(check-sat)
(pop)
(assert (live n))
(assert (and (<= 0 digit) (<= digit 9)))
; Both intermediate operations fit even the smallest Go int (32-bit).
(push)
(assert (or (< (* 10 n) 0) (> (* 10 n) 2147483647)
            (< next 0) (> next 2147483647)))
(check-sat)
(pop)
; Every continuing iteration restores the induction hypothesis.
(push)
(assert (<= next 1000000))
(assert (not (live next)))
(check-sat)
(pop)
; Once the prefix is rejected, appending any further digit cannot bring
; the mathematical value back into the port range (induct over suffix).
(declare-const rejected Int)
(assert (> rejected 1000000))
(assert (or (<= rejected 65535) (<= (+ (* 10 rejected) digit) 1000000)))
(check-sat)
