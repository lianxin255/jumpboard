; 单条 SQLite 语句内的一张有限日志表。时间非 NULL，rowid 唯一，
; (timestamp,rowid) 排成全序。两个方向的零基排名互补。
(set-logic QF_LIA)
(declare-const n Int)
(declare-const keep Int)
(declare-const newest-rank Int)
(assert (>= n 0))
(define-fun overflow () Int (ite (or (< keep 0) (>= keep n)) 0 (- n keep)))
(define-fun retained () Int (ite (< keep 0) n (ite (> keep n) n keep)))

; 负数遵循 SQLite LIMIT 的语义（不限行），0 不保留任何行。
; 输出条数加删除条数总等于输入，包括空表和 keep 大于表长的情况。
(push)
(assert (not (and (>= overflow 0) (>= retained 0) (= (+ overflow retained) n))))
(check-sat)
(pop)

; 旧查询删掉降序窗口之外的行；新查询取升序窗口的前 overflow 行。
; 若两种删除集合有差异，必有一条具备有效排名的记录可作见证。
(assert (and (>= newest-rank 0) (< newest-rank n)))
(define-fun oldest-rank () Int (- n 1 newest-rank))
(assert (distinct (and (>= keep 0) (>= newest-rank keep)) (< oldest-rank overflow)))
(check-sat)

; ListLogs 把日志按 host_id 是否为 NULL 分成两个不相交的分组。
; 对任一待排名行，依次处理其余每一行；ahead 表示该行按 (timestamp,rowid) 在它前面。
; 两组中领先的行数之和等于全表中领先的行数（从空表开始的归纳）。
(reset-assertions)
(declare-const all-before Int)
(declare-const local-before Int)
(declare-const legacy-before Int)
(declare-const ahead Bool)
(declare-const local Bool)
(assert (= all-before (+ local-before legacy-before)))
(assert (distinct (+ all-before (ite ahead 1 0))
                  (+ local-before (ite (and ahead local) 1 0)
                     legacy-before (ite (and ahead (not local)) 1 0))))
(check-sat)
