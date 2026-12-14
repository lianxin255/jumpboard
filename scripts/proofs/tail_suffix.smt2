; 非空、静止文件。窗口首行可以截断，最后一行是否有 LF 与全文件相同。
; LF 数量决定逻辑行数：末字节为 LF 时去掉分割多出来的空元素。
; prefix 是窗口首行之前已结束的行数。line 抽象每行经 CRLF 处理后的内容。
(set-logic QF_AUFLIA)
(declare-const n Int)
(declare-const lf Int)
(declare-const terminated Bool)
(declare-const prefix Int)
(declare-const line (Array Int Int))
(declare-const partial Int)
(define-fun rows () Int (+ lf (ite terminated 0 1)))
(define-fun first () Int (- rows n))
(define-fun at-window ((i Int)) Int (ite (= i 0) partial (select line (+ prefix i))))
(assert (and (> n 0) (>= lf 0) (>= prefix 0)))

; 即使首行截断，只要其后的完整行够 n 行，就可以停止扩大窗口。
(push)
(assert (>= (- lf (ite terminated 1 0)) n))
(assert (< first 1))
(check-sat)
(pop)

; 对返回的任意位置，窗口与全文件选择的行内容相等。
(declare-const k Int)
(push)
(assert (>= first 1))
(assert (and (>= k 0) (< k n)))
(assert (distinct (at-window (+ first k))
                  (select line (+ (- (+ prefix rows) n) k))))
(check-sat)
(pop)

; 不扫描全文件时，换行数等于 n 只在末行无 LF 时足够。
(push)
(assert (= lf n))
(assert (distinct (>= first 1) (not terminated)))
(check-sat)
(pop)
