; Given the identical emitted texts witnessed by the Go generator property,
; a decoder returning only one mode per text cannot restore both originals.
; No assumption about how Parse currently decides the mode is needed.
(set-logic QF_UF)
(declare-sort Mode 0)
(declare-sort Text 0)
(declare-const standard Mode)
(declare-const custom Mode)
(declare-const standard-text Text)
(declare-const custom-text Text)
(declare-fun decode (Text) Mode)
(assert (distinct standard custom))
(assert (= standard-text custom-text))
(assert (= (decode standard-text) standard))
(assert (= (decode custom-text) custom))
(check-sat)
