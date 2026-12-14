; 同一 Store，除目标外另有一个场景；只有一次切换、一次删除，无外部写入或 I/O 错误。
; 状态对只表示目标存在与否，以及持久化设置是否指向目标；初始指针有效。
(set-logic QF_UF)
(declare-const present Bool)
(declare-const active Bool)
(assert (=> active present))
; 在同一写锁内执行存在性检查和切换时，切换成功的条件为目标存在；
; 删除成功的条件为目标存在且没有被选中。
(define-fun can-delete ((p Bool) (a Bool)) Bool (and p (not a)))
(define-fun after-switch-active ((p Bool) (a Bool)) Bool (or p a))
(define-fun after-delete-present ((p Bool) (a Bool)) Bool (and p (not (can-delete p a))))

; 切换在先：不可能双成功或留下悬空指针。
(push)
(define-fun switched-active () Bool (after-switch-active present active))
(assert (or (and present (can-delete present switched-active))
            (and switched-active (not (after-delete-present present switched-active)))))
(check-sat)
(pop)

; 删除在先：下一次切换只能依据删除后的存在性判断。
(push)
(define-fun remaining () Bool (after-delete-present present active))
(assert (or (and (can-delete present active) remaining)
            (and (after-switch-active remaining active) (not remaining))))
(check-sat)
(pop)

; 当前实现允许这个具体交错：检查存在、删除、使用缓存的检查结果写指针。
; 在目标原先存在且不活动的前提下，该交错必然双成功，并留下悬空指针。
(push)
(assert present)
(assert (not active))
(define-fun cached-exists () Bool present)
(define-fun final-present () Bool (after-delete-present present active))
(define-fun final-active () Bool (after-switch-active cached-exists active))
(assert (not (and cached-exists (can-delete present active) final-active (not final-present))))
(check-sat)
(pop)
