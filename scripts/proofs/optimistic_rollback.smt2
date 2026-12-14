; Historical mappings store at 3e435c3. The operation optimistically sets a
; Boolean flag, and on rejection assigns the opposite of the request.
; Assumes one in-flight writer, an existing row, and enabled in {0,1}.
(set-logic QF_LIA)
(declare-const initial Int)
(declare-const requested Int)
(assert (and (<= 0 initial) (<= initial 1) (<= 0 requested) (<= requested 1)))
(define-fun rolledBack () Int (- 1 requested))
(push)
; Necessary and sufficient condition for restoration.
(assert (not (= (= rolledBack initial) (distinct initial requested))))
(check-sat)
(pop)
(push)
; A failed redundant request always changes the original value.
(assert (= initial requested))
(assert (= rolledBack initial))
(check-sat)
(pop)
