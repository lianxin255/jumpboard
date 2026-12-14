; 一次切换 A→B，之后删除 A。B 起初已存在。每个已提交版本都有有效活动 ID。
(set-logic QF_LIA)
(define-fun active-is-a ((v Int)) Bool (= v 0))
(define-fun contains-a ((v Int)) Bool (< v 2))
(define-fun valid ((id-is-a Bool) (list-version Int)) Bool
  (or (not id-is-a) (contains-a list-version)))
(declare-const v Int)
(assert (and (<= 0 v) (<= v 2)))

; 同一版本的列表一定包含活动场景。
(push)
(assert (not (valid (active-is-a v) v)))
(check-sat)
(pop)

; ID 在切换前读，列表在删除后读，组合不属于任何已提交版本。
(push)
(assert (and (= (active-is-a v) (active-is-a 0))
             (= (contains-a v) (contains-a 2))))
(check-sat)
(pop)

; 两次刷新都完整读一个版本。版本 2 已发布后，允许版本 0 覆盖仍会回退。
; 若发布时只接受不早于已发布版本的数据库快照，回退则不可达。
(declare-const published Int)
(declare-const incoming Int)
(define-fun publish-ordered () Int
  (ite (>= incoming published) incoming published))
(push)
(assert (< publish-ordered published))
(check-sat)
(pop)
