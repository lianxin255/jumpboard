; tasks.go: runBackground 接受后置 busy=true，动作完成后一律置 false。
; navigation.go: ResolveConfirm(true) 启动动作时 guard=false。
; active 只数已经接受、尚未运行完动作函数的任务。模型观察点在锁内状态更新后。
(set-logic QF_LIA)
(define-fun accepted ((busy Bool) (guard Bool)) Bool (not (and guard busy)))
(define-fun after-start ((active Int) (busy Bool) (guard Bool)) Int
  (ite (accepted busy guard) (+ active 1) active))
(define-fun busy-after-start ((busy Bool) (guard Bool)) Bool
  (or busy (accepted busy guard)))
; 从空闲开始，先接受普通任务，再确认，再完成确认动作。首任务仍在。
(define-fun first () Int (after-start 0 false true))
(define-fun first-busy () Bool (busy-after-start false true))
(define-fun both () Int (after-start first first-busy false))
(define-fun after-confirm-finishes () Int (- both 1))
(push)
(assert (not (and (= both 2) (= after-confirm-finishes 1)
                  (= (after-start after-confirm-finishes false true) 2))))
(check-sat)
(pop)
; 若所有这些入口都用同一忙碌保护，从一致状态启动一个动作仍满足互斥。
(declare-const active Int)
(declare-const busy Bool)
(assert (and (<= 0 active) (<= active 1) (= busy (= active 1))))
(define-fun next () Int (after-start active busy true))
(assert (not (and (<= 0 next) (<= next 1)
                  (= (busy-after-start busy true) (= next 1)))))
(check-sat)
