; RuleState 的顺序查询与反向建表等价。有限列表，输入在锁内静止。
; ID、每行已算出的状态分别抽象为无解释类型。此模型不证明实际监听状态。
(set-logic ALL)
(declare-sort ID 0)
(declare-sort State 0)
(declare-const missing State)
(declare-const key ID)
(declare-const query ID)
(declare-const state State)
; 空列表：新索引中每个查询都应当读到缺省值。
(assert (distinct (select ((as const (Array ID State)) missing) query) missing))
(check-sat)
(reset-assertions)
; 归纳假设：后缀索引对本次任意查询等于顺序查找后缀的结果。
(declare-const suffix (Array ID State))
(declare-const suffix-result State)
(assert (= (select suffix query) suffix-result))
; 将首行插入后，命中时该行优先；否则仍取后缀结果。
(assert (distinct (select (store suffix key state) query)
                  (ite (= key query) state suffix-result)))
(check-sat)
