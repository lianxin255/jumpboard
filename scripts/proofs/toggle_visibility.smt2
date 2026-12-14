; 单次成功启停，配置原先已应用，无其他设置 Dirty 的操作。
; 整数为事件的逻辑顺序。读者先读数据库，再调用 Dirty。
(set-logic QF_LIA)
(define-fun mixed ((commit Int) (mark Int) (readRow Int) (readDirty Int)) Bool
  (and (< commit readRow) (< readRow readDirty) (< readDirty mark)))
(declare-const commit Int)
(declare-const mark Int)
(declare-const logStart Int)
(declare-const readRow Int)
(declare-const readDirty Int)
(assert (< commit mark))
(assert (< mark logStart))
(push)
; 日志请求已开始且仍在等待时，两次读不可能得到新规则、旧标记。
(assert (< logStart readRow))
(assert (mixed commit mark readRow readDirty))
(check-sat)
(pop)
; 构造允许的顺序：提交、读规则、读 Dirty、标记、日志。
; 在这个见证中，两次读取确实观察到了不同版本。
(assert (not (and (< 0 3) (< 3 4) (mixed 0 3 1 2))))
(check-sat)
