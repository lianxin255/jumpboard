; internal/store/settings.go 的 ListSnapshots、TrimSnapshots 按同一对键降序。
; 模型是一张静止的有限表，created_at 为整数，rowid 互异，应用生成的 id 非空且唯一。
; 对每个反命题运行 z3 scripts/proofs/snapshot_order.smt2，均应得到 unsat。
(set-logic QF_LIA)
(define-fun ahead ((a Int) (i Int) (b Int) (j Int)) Bool
  (or (> a b) (and (= a b) (> i j))))
(declare-const a Int)
(declare-const b Int)
(declare-const c Int)
(declare-const i Int)
(declare-const j Int)
(declare-const k Int)

; 不同记录恰有一个方向领先；同一记录不能领先自身。
(push)
(assert (distinct i j))
(assert (= (ahead a i b j) (ahead b j a i)))
(check-sat)
(pop)
(push)
(assert (ahead a i a i))
(check-sat)
(pop)

; 传递性：排在 A 前面的任意记录也排在 B 前面，只要 A 在 B 前面。
(push)
(assert (ahead c k a i))
(assert (ahead a i b j))
(assert (not (ahead c k b j)))
(check-sat)
(pop)

; 同一毫秒的两行中，较大的 rowid 在前。普通自动生成且不溢出的 rowid
; 满足后一条插入的 rowid 较大这一前提。
(push)
(assert (> j i))
(assert (not (ahead a j a i)))
(check-sat)
(pop)

; 令 rank 为领先它的行数。A 领先 B 时，B 至少多计 A 本身。
; 对其余记录逐行计数：初值为 0 与 1，每增加一行都保留严格不等式。
(declare-const rankA Int)
(declare-const rankB Int)
(push)
(assert (ahead a i b j))
(assert (< rankA rankB))
(assert (>= (+ rankA (ite (ahead c k a i) 1 0))
            (+ rankB (ite (ahead c k b j) 1 0))))
(check-sat)
(pop)

; LIMIT keep 选取 rank < keep 的前缀。以非空且唯一的 id 做 NOT IN 删除
; 其余行，不能出现较旧的 B 保留、较新的 A 被删的组合。
(declare-const keep Int)
(push)
(assert (>= keep 0))
(assert (< rankA rankB))
(assert (< rankB keep))
(assert (>= rankA keep))
(check-sat)
(pop)
