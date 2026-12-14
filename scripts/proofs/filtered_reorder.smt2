; ReorderFilteredMappings 的循环。ID 用不透明值表示。适用于任意有限行数。
; 前提：库中 ID 唯一，shown 是某个可见子集的排列。因此可见槽总数等于 m。
; rank(p) 是位置 p 之前可见槽的个数，按 visible(p) 递增。模型不涉及 SQLite。
(set-logic QF_AUFLIA)
(declare-sort ID 0)
(declare-const ids (Array Int ID))
(declare-const shown (Array Int ID))
(declare-const visible (Array ID Bool))
(declare-const out (Array Int ID))
(declare-fun rank (Int) Int)
(declare-const n Int)
(declare-const m Int)
(declare-const p Int)
(declare-const k Int)
(declare-const j Int)
(define-fun seen ((i Int)) Bool (select visible (select ids i)))
(define-fun expected ((i Int)) ID
  (ite (seen i) (select shown (rank i)) (select ids i)))
(define-fun next-out () (Array Int ID)
  (store out p (ite (seen p) (select shown j) (select ids p))))
(define-fun next-j () Int (ite (seen p) (+ j 1) j))
(assert (and (<= 0 m) (<= m n) (= (rank 0) 0) (= (rank n) m)))

; 初始游标为 0，已处理的前缀为空。
(push)
(assert (or (distinct 0 (rank 0)) (and (<= 0 k) (< k 0))))
(check-sat)
(pop)

; 归纳步：当前游标等于已处理可见槽数。一次迭代只写 p，k 任意。
(push)
(assert (and (<= 0 p) (< p n) (= j (rank p))))
(assert (= (rank (+ p 1)) (+ (rank p) (ite (seen p) 1 0))))
(assert (and (<= 0 (rank p)) (<= (rank (+ p 1)) m)))
(assert (=> (and (<= 0 k) (< k p)) (= (select out k) (expected k))))
; 仅可见行索引 shown，索引有效，之后游标仍等于 rank。
(push)
(assert (or (and (seen p) (or (< j 0) (>= j m)))
            (distinct next-j (rank (+ p 1)))))
(check-sat)
(pop)
; 扩展后的整个前缀符合规格：隐藏位置保留原 ID，
; 第 r 个可见位置得到 shown[r]。涵盖新写的位置及之前所有位置。
(assert (and (<= 0 k) (< k (+ p 1)) (distinct (select next-out k) (expected k))))
(check-sat)
(pop)

; 循环结束：在上述前提下，写回前的 j != len(shown) 检查不能拒绝。
(push)
(assert (and (= p n) (= j (rank p)) (distinct j m)))
(check-sat)
(pop)
