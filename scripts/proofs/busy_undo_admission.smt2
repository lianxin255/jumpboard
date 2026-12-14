; 撤销候选在同一把锁内核对按钮身份、判忙、消费回调。0 表示没有待执行回调。
; 一步只描述一次点击的准入。任务完成可释放 busy；新的可撤销操作可发布新身份。
; 不假设提示一直存在：超时、关闭应用、替换提示均超出重试保证。
(set-logic QF_LIA)
(declare-const pending Int)
(declare-const clicked Int)
(declare-const busy Bool)
(define-fun accepts ((p Int) (c Int) (b Bool)) Bool
  (and (> c 0) (= p c) (not b)))
(define-fun after-click ((p Int) (c Int) (b Bool)) Int
  (ite (accepts p c b) 0 p))
(assert (> pending 0))

; 同一提示在忙碌时点击保持待执行。以此为归纳步，任意次拒绝后仍可重试。
(push)
(assert (not (accepts (after-click pending pending true) pending false)))
(check-sat)
(pop)

; 成功后，即便后台已结束，原按钮也不能再次执行同一回调。
(push)
(assert (accepts (after-click pending pending false) pending false))
(check-sat)
(pop)

; 用户点到旧按钮时，无论当前是否忙碌，都不能启动或清除新的撤销动作。
(push)
(assert (distinct clicked pending))
(assert (or (accepts pending clicked busy)
            (distinct (after-click pending clicked busy) pending)))
(check-sat)
(pop)

; 当前实现的反例：先消费再判忙，拒绝后用普通提示替换。
; 此固定轨迹既没有执行回调，也失去忙碌结束后的重试资格。
(define-fun old-pending-after-refusal () Int 0)
(push)
(assert (or (accepts pending pending true)
            (accepts old-pending-after-refusal pending false)))
(check-sat)
(pop)
