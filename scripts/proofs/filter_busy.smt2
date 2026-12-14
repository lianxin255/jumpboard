; 同一个 App；每次提交、返回、清除对筛选状态的修改都在 mu 内完成。
; pending 统计已获准且尚未返回的请求。返回只来自先前获准的请求。
(set-logic QF_LIA)
(define-fun valid ((busy Bool) (pending Int)) Bool
  (= pending (ite busy 1 0)))
(push)
(assert (not (valid false 0)))
(check-sat)
(pop)

(declare-const busy Bool)
(declare-const pending Int)
(declare-const event Int) ; 0 提交，1 返回，2 清除
(assert (and (<= 0 event) (<= event 2) (valid busy pending)))
(assert (=> (= event 1) (> pending 0)))
(define-fun accepted () Bool (and (= event 0) (not busy)))
(define-fun nextPending () Int
  (+ pending (ite accepted 1 0) (ite (= event 1) (- 1) 0)))
(define-fun nextBusy () Bool
  (ite (= event 0) true (ite (= event 1) false busy)))
(assert (not (valid nextBusy nextPending)))
(check-sat)
