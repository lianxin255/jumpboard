; 已解码行的主机按首次出现顺序存入列表。空字符串跳过。
; 证明按长度截断的流式列表始终等于完整去重列表的前 20 项。
; 解码错误时两端均丢弃结果并返回 nil，此行为由实现测试单独验证。
(set-logic ALL)
(define-fun cap ((n Int)) Int (ite (< n 20) n 20))
(declare-const n Int)
(assert (>= n 0))
(declare-const full (Array Int String))
(declare-const kept (Array Int String))
(declare-const host String)
(declare-const i Int)
(define-fun valid ((i Int) (n Int)) Bool (and (<= 0 i) (< i n)))
(define-fun member ((a (Array Int String)) (n Int) (h String)) Bool
  (exists ((j Int)) (and (valid j n) (= (select a j) h))))
; 归纳假设：截断列表长度为 cap(n)，其每个有效元素与完整列表相同。
(assert (forall ((j Int)) (=> (valid j (cap n)) (= (select full j) (select kept j)))))
(define-fun grow-full () Bool (and (distinct host "") (not (member full n host))))
(define-fun grow-kept () Bool (and (< (cap n) 20) (distinct host "") (not (member kept (cap n) host))))
(define-fun full-next () Int (+ n (ite grow-full 1 0)))
(define-fun kept-next () Int (+ (cap n) (ite grow-kept 1 0)))
; 基例：空列表的有效区间为空。
(push)
(assert (or (distinct (cap 0) 0) (valid i 0)))
(check-sat)
(pop)
; 归纳步一：追加或忽略任意主机后，两个结果的长度仍满足截断关系。
(push)
(assert (distinct (cap full-next) kept-next))
(check-sat)
(pop)
; 归纳步二：下一前缀中任意有效位置仍取到相同的主机。
(push)
(assert (valid i kept-next))
(assert (distinct (ite (and grow-full (= i n)) host (select full i))
                  (ite (and grow-kept (= i (cap n))) host (select kept i))))
(check-sat)
(pop)
