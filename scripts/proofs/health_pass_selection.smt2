; Model one SQLite snapshot and one workspace. A scan error anywhere in
; its enabled rows causes RunOnce to discard the whole batch.
(set-logic ALL)
(declare-sort Row 0)
(declare-fun selected (Row) Bool) ; workspace_id = ? and enabled = 1
(declare-fun decodes (Row) Bool) ; all columns scanned successfully
(declare-fun checked (Row) Bool) ; scanned health_check_enabled equals 1
(declare-fun nonzero (Row) Bool) ; SQL health_check_enabled IS NOT 0
; An integer flag decoded as 1 cannot be SQL integer zero.
(assert (forall ((r Row)) (=> (and (decodes r) (checked r)) (nonzero r))))
(define-fun gate () Bool (exists ((r Row)) (and (selected r) (nonzero r))))
(define-fun scanBefore () Bool (forall ((r Row)) (=> (selected r) (decodes r))))
(define-fun scanAfter () Bool (forall ((r Row)) (=> (and gate (selected r)) (decodes r))))
(declare-const r Row)
(define-fun oldProbe () Bool (and scanBefore (selected r) (checked r)))
(define-fun newProbe () Bool (and scanAfter gate (selected r) (checked r)))
(assert (distinct oldProbe newProbe))
(check-sat)
