; For integer ranks and atomic serialized admissions, across all native bounds.
(set-logic QF_LIA)
(declare-const limit Int)
(declare-const tail Int)
(declare-const proposed Int)
(assert (<= tail limit))
(define-fun step ((x Int)) Int (ite (< x limit) (+ x 1) x))
(define-fun admitted ((x Int)) Int (ite (< x limit) 1 0))

; When full there is no representable strict successor, even with gaps below.
(push)
(assert (= tail limit))
(assert (and (> proposed tail) (<= proposed limit)))
(check-sat)
(pop)

; Two serialized requests consume exactly min(2, remaining slots).
(push)
(assert (distinct (+ (admitted tail) (admitted (step tail)))
                  (ite (>= (- limit tail) 2) 2 (- limit tail))))
(check-sat)
(pop)

; Two accepted requests receive distinct, increasing, in-range ranks.
(push)
(assert (= 2 (+ (admitted tail) (admitted (step tail)))))
(assert (not (and (< tail (step tail)) (< (step tail) (step (step tail)))
                  (<= (step (step tail)) limit))))
(check-sat)
(pop)
