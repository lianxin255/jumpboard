; 前两个命题覆盖一条规则与一份快照。写事务一次提交两个相同的版本标记。
; rule(v)、snapshot(v) 表示在已提交版本 v 可见的标记，测试用版本号本身作标记。
(set-logic QF_UFLIA)
(define-fun rule ((v Int)) Int v)
(define-fun snapshot ((v Int)) Int v)
(declare-const first Int)
(declare-const second Int)
(declare-const committed Int)
(assert (and (>= first 0) (>= second first)))

; 两次读取固定在同一版本，则两个标记不能不同。
(push)
(assert (= first second))
(assert (distinct (rule first) (snapshot second)))
(check-sat)
(pop)

; 中间恰有一次提交：导出结果不可能与任何单一已提交版本的两个标记相符。
(push)
(assert (= second (+ first 1)))
(assert (and (= (rule first) (rule committed))
             (= (snapshot second) (snapshot committed))))
(check-sat)
(pop)

; 每种字段在每个已提交版本的值任意。用整数表示字段内容，只比较相等性。
; 这允许相邻提交复用同一内容，也允许同一提交内四种字段各不相同。
(declare-fun field (Int Int) Int)
(declare-const hostVersion Int)
(declare-const ruleVersion Int)
(declare-const snapshotVersion Int)
(declare-const logVersion Int)
(define-fun matchesVersion ((v Int)) Bool
  (and (= (field 0 hostVersion) (field 0 v))
       (= (field 1 ruleVersion) (field 1 v))
       (= (field 2 snapshotVersion) (field 2 v))
       (= (field 3 logVersion) (field 3 v))))

; 读事务固定在 first：导出四项必与该版本的内容逐项相符。
(push)
(assert (= first hostVersion ruleVersion snapshotVersion logVersion))
(assert (not (matchesVersion first)))
(check-sat)
(pop)

; 可复现反例的前提：每个已提交版本同时写入四个相同标记。
; 只要求跨越的这次提交改变标记；其它提交可重复使用标记。
(declare-fun marker (Int) Int)
(define-fun mixedMatches ((v Int)) Bool
  (and (= (marker hostVersion) (marker v))
       (= (marker ruleVersion) (marker v))
       (= (marker snapshotVersion) (marker v))
       (= (marker logVersion) (marker v))))
(push)
(assert (= second (+ first 1)))
(assert (distinct (marker first) (marker second)))
(assert (= hostVersion first))
(assert (= logVersion second))
(assert (<= hostVersion ruleVersion snapshotVersion logVersion))
; 覆盖提交落在三处读取间隙的全部情况。任一已提交版本都无法解释混合结果。
(assert (mixedMatches committed))
(check-sat)
(pop)
