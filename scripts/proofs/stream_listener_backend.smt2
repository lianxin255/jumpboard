; TCP forwards each new connection on this listener to its current upstream.
; Apply keeps the existing listener for A, then retargets that listener to B.
; Both reported rows cannot match the target after the successful apply.
(set-logic QF_UF)
(declare-sort Backend 0)
(declare-const a Backend)
(declare-const b Backend)
(declare-const target Backend)
(assert (distinct a b))
(assert (= target b))
(assert (and (= a target) (= b target)))
(check-sat)
