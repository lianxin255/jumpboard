; TailFile reads the window [size-width, size) in a non-empty file.
; Go int64 addition is modeled by checking the mathematical sum fits
; before it is used. An empty file exits before this loop.
(set-logic QF_LIA)
(declare-const size Int)
(declare-const width Int)
(define-fun smaller ((a Int) (b Int)) Int (ite (< a b) a b))
(define-fun initial () Int (smaller size 32768))
(define-fun next () Int (+ width (smaller width (- size width))))
(assert (and (> size 0) (<= size 9223372036854775807)))

; Initialization gives a legal, non-empty suffix.
(push)
(assert (not (and (> initial 0) (<= initial size))))
(check-sat)
(pop)

; Every continuing step grows the window, keeps the offset non-negative
; and strictly decreases the non-negative termination measure size-width.
(assert (and (> width 0) (< width size)))
(push)
(assert (not (and (> next width) (<= next size)
                  (>= (- size next) 0) (< (- size next) (- size width)))))
(check-sat)
(pop)

; width never wraps at the signed 64-bit boundary.
(push)
(assert (> next 9223372036854775807))
(check-sat)
(pop)

; Before a last, potentially capped read, the sum of bytes read is less
; than twice the current width: base case = initial, inductive step below.
(declare-const total Int)
(assert (and (>= total width) (< total (* 2 width))))
(push)
(assert (< next size))
(assert (>= (+ total next) (* 2 next)))
(check-sat)
(pop)

; Including a last capped read, total reads fewer than three file lengths.
(push)
(assert (= next size))
(assert (>= (+ total next) (* 3 size)))
(check-sat)
(pop)
