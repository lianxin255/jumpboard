; 行标识整条记录。local 表示该行通过文本、分组和启停条件，ai 表示其 ID 命中。
; 在一次绘制期间两者固定。输入可含任意数量的行和重复行。
(set-logic ALL)
(declare-sort Row 0)
(declare-datatypes () ((Rows (end) (cons (head Row) (tail Rows)))))
(declare-fun local (Row) Bool)
(declare-fun ai (Row) Bool)
(declare-const active Bool)
(define-fun keepAI ((x Row)) Bool (or (not active) (ai x)))
(define-fun-rec localRows ((xs Rows)) Rows
  (ite ((_ is end) xs) end
    (ite (local (head xs)) (cons (head xs) (localRows (tail xs))) (localRows (tail xs)))))
(define-fun-rec aiRows ((xs Rows)) Rows
  (ite ((_ is end) xs) end
    (ite (keepAI (head xs)) (cons (head xs) (aiRows (tail xs))) (aiRows (tail xs)))))
(define-fun-rec fused ((xs Rows)) Rows
  (ite ((_ is end) xs) end
    (ite (and (keepAI (head xs)) (local (head xs)))
      (cons (head xs) (fused (tail xs))) (fused (tail xs)))))
; 空表与归纳步均以序列相等为条件，顺序、记录和重复次数一起比较。
(push)
(assert (distinct (aiRows (localRows end)) (fused end)))
(check-sat)
(pop)
(declare-const x Row)
(declare-const xs Rows)
(assert (= (aiRows (localRows xs)) (fused xs)))
(assert (distinct (aiRows (localRows (cons x xs))) (fused (cons x xs))))
(check-sat)
