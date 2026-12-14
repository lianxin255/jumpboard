; 两条历史从同一批量写入结束时分叉。第一条无后续写入，
; 第二条在同一毫秒内由另一连接把开关改走，再改回。
; 观察范围为开关、毫秒更新时间，以及可相等的其他行字段。
; 若产品要求撤销保留后来的明确选择，两条历史需要相反的结果。
(set-logic QF_UFLIA)
(declare-const target Bool)
(declare-const tick Int)
(declare-const other-fields Int)
; 函数代表任意仅看原批量目标和当前上述行字段的确定性撤销算法。
(declare-fun undo (Bool Bool Int Int) Bool)
(define-fun assign-switch ((previous Bool) (requested Bool)) Bool requested)
(define-fun same ((x Bool)) Bool (assign-switch (assign-switch x (not x)) x))
(push)
(assert (distinct (same target) target))
(check-sat)
(pop)
; 无后写时恢复原开关；有后写时保留最后选择。
(assert (= (undo target target tick other-fields) (not target)))
(assert (= (undo target (same target) tick other-fields) target))
(check-sat)
