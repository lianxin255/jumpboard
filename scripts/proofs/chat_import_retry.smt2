; One immutable create-only batch. n counts rows added by this batch.
; Writers serialize, consult the durable pending bit inside the transaction,
; and commit inserts and the marker together. Other batches are out of scope.
(set-logic QF_LIA)
(declare-const size Int)
(assert (> size 0))
(define-fun valid ((n Int) (pending Bool)) Bool
  (= n (ite pending 0 size)))
(define-fun adds ((n Int) (pending Bool) (commit Bool)) Int
  (ite (and pending commit) (+ n size) n))
(define-fun remains ((pending Bool) (commit Bool)) Bool
  (and pending (not commit)))
(declare-const n Int)
(declare-const pending Bool)
(declare-const commit Bool)
; Base case and induction step: every history of attempts stays valid.
(push)
(assert (not (valid 0 true)))
(check-sat)
(pop)
(push)
(assert (valid n pending))
(assert (not (valid (adds n pending commit) (remains pending commit))))
(check-sat)
(pop)
; After any first attempt, a successful retry ends with exactly one batch.
(push)
(assert (distinct (adds (adds 0 true commit) (remains true commit) true) size))
(check-sat)
(pop)
; Witness: separate commits leave the rows behind on marker failure.
; Returning an error affects the caller, not these durable rows.
(push)
(assert (valid size true))
(check-sat)
(pop)
; A stale pending=true read outside the transaction also duplicates a batch
; after another writer has committed. Atomic writes alone cannot prevent it.
(push)
(assert (= (adds size true true) size))
(check-sat)
(pop)
