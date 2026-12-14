; A bucket is the sequence of enabled rule identities in one protocol.
; Emission reads the four buckets in a fixed order. All other rule fields
; and generator options are held constant. Distinct IDs model distinct blocks.
(set-logic ALL)
(define-sort Bucket () (Seq Int))
(define-sort Groups () (Array Int Bucket))
(define-fun add ((g Groups) (p Int) (id Int)) Groups
  (store g p (seq.++ (select g p) (seq.unit id))))
(declare-const g Groups)
(declare-const p Int)
(declare-const q Int)
(declare-const a Int)
(declare-const b Int)
(assert (distinct a b))

; Adjacent appends to different groups commute in every starting state.
(push)
(assert (distinct p q))
(assert (distinct (add (add g p a) q b) (add (add g q b) p a)))
(check-sat)
(pop)

; Inside one group the first appended identity remains at the old tail.
(push)
(define-fun tail () Int (seq.len (select g p)))
(assert (distinct (seq.nth (select (add (add g p a) p b) p) tail) a))
(check-sat)
(pop)

; A decoder of the emitted text cannot return both original orderings.
(declare-sort Text 0)
(declare-fun emit (Groups) Text)
(declare-fun first-of-pair (Text) Int)
(assert (distinct p q))
(assert (= (first-of-pair (emit (add (add g p a) q b))) a))
(assert (= (first-of-pair (emit (add (add g q b) p a))) b))
(check-sat)
