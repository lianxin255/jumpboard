; c29aea3, one Electron before-quit dispatch per step. The pending quit is
; dispatched fairly, stop always settles, a successful stop clears running,
; and closeDb returns. A rejection in this model leaves running unchanged.
(set-logic QF_LIA)
(declare-const running Bool)
(declare-const remaining Int) ; number of rejections before stop succeeds
(declare-const exited Bool)
(declare-const closes Int)
(define-fun rank ((r Bool) (k Int) (done Bool)) Int
  (ite done 0 (ite r (+ k 2) 1)))
(define-fun reject () Bool (and running (> remaining 0)))
(define-fun next-running () Bool (and (not exited) reject))
(define-fun next-remaining () Int
  (ite (and (not exited) reject) (- remaining 1) remaining))
(define-fun next-exited () Bool (or exited (not running)))
(define-fun next-closes () Int (+ closes (ite (and (not exited) (not running)) 1 0)))
(assert (>= remaining 0))

; With finite remaining failures, every dispatched step before exit consumes
; exactly one unit of a positive integer rank.
(push)
(assert (not exited))
(assert (not (and (> (rank running remaining exited) 0)
  (>= next-remaining 0)
  (= (rank next-running next-remaining next-exited)
     (- (rank running remaining exited) 1)))))
(check-sat)
(pop)

; From closes=0 and exited=false the only close accompanies the exit pass.
(push)
(assert (= closes (ite exited 1 0)))
(assert (distinct next-closes (ite next-exited 1 0)))
(check-sat)
(pop)

; One permanent-failure dispatch: a rejected stop leaves running true,
; prevents exit, and schedules the same before-quit listener again.
(declare-const pending Bool)
(define-fun rejected-pass () Bool (and pending running (not exited)))
(push)
(assert rejected-pass)
(define-fun retry-pending () Bool rejected-pass)
(define-fun retry-exited () Bool (or exited (and pending (not running))))
(define-fun retry-closes () Int (+ closes (ite (and pending (not running)) 1 0)))
(assert (not (and (= retry-pending pending) (= retry-exited exited) (= retry-closes closes))))
(check-sat)
(pop)
