; 输入族：固定 ASCII 网关根（非空、无尾斜杠、不以 /v1 结尾）后接 n 个 /V1。
; p 是根的字节数。旧实现每次调用 ToLower，其 ASCII 判定循环遍历整个字符串。
; 只计该循环，故不给第二遍转换、分配、HTTP 或墙钟耗时定价。
(set-logic QF_NIA)
(declare-const p Int)
(declare-const n Int)
(assert (and (> p 0) (>= n 0)))
; twice 是累计扫描字节数的两倍，避免整数除法。n=0 仍须检查一次根。
(define-fun twice ((k Int)) Int (+ (* 2 p (+ k 1)) (* 3 k (+ k 1))))
(push)
(assert (distinct (twice 0) (* 2 p)))
(check-sat)
(pop)
; 最外一次读取 p+3(n+1) 字节，然后进入 n 的子问题。
(push)
(assert (distinct (twice (+ n 1)) (+ (twice n) (* 2 (+ p (* 3 (+ n 1)))))))
(check-sat)
(pop)
; 针对所有 n 的二次下界。
(push)
(assert (< (twice n) (* 3 n n)))
(check-sat)
(pop)
; 对照补丁只在路径上比较至多 3 个末尾字节。对于上述输入族，
; 每次成功比较只剥一个后缀，另预留最终失败比较，累计上界是 3(n+1)。
(define-fun suffix-budget ((k Int)) Int (* 3 (+ 1 k)))
(push)
(assert (or (< (suffix-budget 0) 3)
            (< (suffix-budget (+ n 1)) (+ 3 (suffix-budget n)))))
(check-sat)
(pop)
; 路径中也允许重复的斜杠。a 表示 authority 之后的起始偏移，
; end 是当前结尾，slashes 是剥去三字节后由 TrimRight 消耗的斜杠数。
(declare-const a Int)
(declare-const end Int)
(declare-const slashes Int)
(assert (and (>= a 0) (>= (- end a) 3)
             (>= slashes 0) (<= slashes (- end a 3))))
(define-fun next-end () Int (- end 3 slashes))
(assert (or (< next-end a) (>= next-end end)))
(check-sat)
