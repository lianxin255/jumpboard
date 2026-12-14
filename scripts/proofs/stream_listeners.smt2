; GenerateReport 先收集所有启用的 TCP/UDP 行，renderStream 再检查端口。
; 模型只统计 renderStream 直接生成的 server 和 listen，不解释用户指令文本。
(set-logic QF_LIA)
(declare-const enabled Bool)
(declare-const protocol Int) ; 1 = TCP，2 = UDP，其余协议不进入 stream。
(declare-const port Int)
(define-fun selected () Bool (and enabled (or (= protocol 1) (= protocol 2))))
(define-fun valid () Bool (and (<= 1 port) (<= port 65535)))
(define-fun safe () Int (ite (or (< port 1) (> port 65535)) 0 port))
(define-fun emits () Bool (and selected (distinct safe 0)))
; 任意整数端口：恰好在规则启用、协议匹配且端口有效时生成一个监听。
(push)
(assert (distinct emits (and selected valid)))
(check-sat)
(pop)

; 前缀里的候选行分为已生成 server 的行和因端口被跳过的行。
(define-fun partition ((rows Int) (servers Int) (skipped Int)) Bool
  (and (>= servers 0) (>= skipped 0) (= rows (+ servers skipped))))
(push)
(assert (not (partition 0 0 0)))
(check-sat)
(pop)
(declare-const rows Int)
(declare-const servers Int)
(declare-const skipped Int)
(assert (partition rows servers skipped))
(push)
(assert (not (partition (+ rows (ite selected 1 0))
                        (+ servers (ite emits 1 0))
                        (+ skipped (ite (and selected (not valid)) 1 0)))))
(check-sat)
(pop)
; 有 stream 而无 server，等价于有候选行且其端口全部被跳过。
(assert (distinct (and (> rows 0) (= servers 0))
                  (and (> skipped 0) (= skipped rows))))
(check-sat)
