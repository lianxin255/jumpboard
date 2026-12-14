; Reload 保留上次读出的行，前提是这次读到的计数与上次发布时记下的相同。
; 一次写有尝试时刻 a 与提交时刻 c，读行在它提交之后才看得见。
; Reload 先读计数（s：本池语句数，v：data_version），后读行（r）。
; 下一次 Reload 读计数不早于上一次读行（r <= s2，r <= v2）。
; 「陈旧」指上次的行没有反映一次写（c >= r），而它在下一次 Reload
; 之前已经提交（c < s2 或 c < v2），两次计数却相同。
(set-logic QF_LIA)

; 一、本池的写。计数在语句尝试时增加，所以 a 之前的计数读不含它，
; 之后的含它。池只有一个连接，事务独占它：读行之前已尝试的写，
; 在读行之前已经提交，读不会落在一次写的尝试与提交之间。
(push)
(declare-const a Int)
(declare-const c Int)
(declare-const s Int)
(declare-const r Int)
(declare-const s2 Int)
(assert (<= a c))
(assert (<= s r))
(assert (<= r s2))
(assert (=> (< a r) (< c r)))
(assert (not (< c r)))
(assert (< c s2))
(assert (= (< a s) (< a s2)))
; 期望 unsat：计数相同则陈旧不可能。
(check-sat)
(pop)

; 二、别的连接的提交。它不进本池的计数，只让 data_version 前进；
; 提交发生在读版本之后，版本才变。提交在 v 之前 → 行读于 v 之后 → 反映。
(push)
(declare-const cx Int)
(declare-const v Int)
(declare-const ry Int)
(declare-const v2 Int)
(assert (<= v ry))
(assert (<= ry v2))
(assert (not (< cx ry)))
(assert (< cx v2))
(assert (= (< cx v) (< cx v2)))
; 期望 unsat。
(check-sat)
(pop)

; 三、把计数放到读行之后：写在上次读行与读计数之间尝试并提交，
; 行不含它而计数含它。下次计数相同，陈旧的行被继续发布。
; 同一连接上的提交不移动 data_version，所以它救不了这个顺序。
; 断言「不陈旧」的三种出路，期望 unsat：三条路都被这个时序堵死。
(push)
(declare-const a3 Int)
(declare-const c3 Int)
(declare-const s3 Int)
(declare-const r3 Int)
(declare-const s32 Int)
(assert (<= r3 s3))
(assert (< r3 a3))
(assert (<= a3 c3))
(assert (< c3 s3))
(assert (<= s3 s32))
(assert (or (< c3 r3) (not (< c3 s32)) (not (= (< a3 s3) (< a3 s32)))))
(check-sat)
(pop)

; 四、把版本放到读行之后：别的连接在上次读行与读版本之间提交。
(push)
(declare-const cx4 Int)
(declare-const v4 Int)
(declare-const r4 Int)
(declare-const v42 Int)
(assert (<= r4 v4))
(assert (< r4 cx4))
(assert (< cx4 v4))
(assert (<= v4 v42))
(assert (or (< cx4 r4) (not (< cx4 v42)) (not (= (< cx4 v4) (< cx4 v42)))))
(check-sat)
(pop)
