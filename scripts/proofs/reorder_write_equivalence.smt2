; ReorderMappings 的每一步给指定场景内的现有 ID 赋予输入下标。
; 比较最终的非 NULL 整数排序号，假设两次执行具有相同输入、行归属和提交结果。
; 排除触发器副作用、变更计数、提交失败和外部观察者。
(set-logic QF_AUFLIA)
(define-sort Orders () (Array Int Int))
(declare-const before Orders)
(declare-const candidate Orders)
(declare-const id Int)
(declare-const pos Int)
(declare-const matches Bool)
(define-fun assign ((s Orders)) Orders
  (ite matches (store s id pos) s))
(define-fun assign-if-changed ((s Orders)) Orders
  (ite (and matches (distinct (select s id) pos)) (store s id pos) s))
; 空前缀从同一份行数据开始。对任意相等前缀证明一步仍相等；
; 由有限序列归纳，重复 ID、缺失 ID 和不连续旧排序号均适用。
(push)
(assert (= before candidate))
(assert (distinct (assign before) (assign-if-changed candidate)))
(check-sat)
(pop)
; 写入后其他行保持原值。当前 ID 只有在属于该场景时才取得目标排序号。
(declare-const observed Int)
(assert (distinct (select (assign-if-changed before) observed)
  (ite (and matches (= observed id)) pos (select before observed))))
(check-sat)
