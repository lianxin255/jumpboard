; One undoable offer, while it is current. Expiry, replacement and the
; eventual success of the database write are outside this transition.
(set-logic QF_LIA)
(declare-const pending Bool)
(declare-const busy Bool)
(declare-const closing Bool)
(declare-const current Int)
(declare-const clicked Int)
(declare-const starts Int)
(define-fun accepted () Bool
  (and pending (= current clicked) (not busy) (not closing)))
(define-fun pending-next () Bool (and pending (not accepted)))
(define-fun starts-next () Int (+ starts (ite accepted 1 0)))
(define-fun accounted ((p Bool) (n Int)) Bool
  (and (>= n 0) (= (+ n (ite p 1 0)) 1)))

; A new offer has one opportunity and no accepted execution.
(push)
(assert (not (accounted true 0)))
(check-sat)
(pop)

; Each click conserves that opportunity, across arbitrarily many clicks.
(push)
(assert (accounted pending starts))
(assert (not (accounted pending-next starts-next)))
(check-sat)
(pop)

; A stale button, a busy executor and a closing app cannot consume it.
(push)
(assert (or (distinct current clicked) busy closing))
(assert (or (distinct pending-next pending) (distinct starts-next starts)))
(check-sat)
(pop)

; When the same offer survives until an idle retry, it is admitted.
(push)
(assert (and pending (= current clicked) (not busy) (not closing)))
(assert (or pending-next (distinct starts-next (+ starts 1))))
(check-sat)
(pop)
