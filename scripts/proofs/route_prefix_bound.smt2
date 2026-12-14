; Strings represent sequences of bytes, including the empty request target.
; The segment-boundary check can only discard ordinary prefix matches.
(set-logic QF_SLIA)
(declare-const path String)
(declare-const prefix String)
(define-fun possible () Bool (or (= prefix "/") (str.prefixof prefix path)))
(define-fun bound () Int (ite (= path "") 1 (str.len path)))
(assert possible)
(assert (> (str.len prefix) bound))
(check-sat)
