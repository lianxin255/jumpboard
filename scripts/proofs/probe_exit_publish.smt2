; 从 connectProbe 清除 done 后开始，只考虑一次成功拨号和至多一次退出。
; 两个写入点都持有 termMu，可使用互异的整数表示取得锁的顺序。
; 在安装句柄之后观察，对“尚未退出”另外建模。
(set-logic QF_LIA)
(declare-const publish Int)
(declare-const exited Int)
(declare-const observed Int)
(declare-const has-exit Bool)
(assert (<= 0 publish))
(assert (<= publish observed))
(assert (=> has-exit (and (<= 0 exited) (distinct exited publish))))
(define-fun exit-seen () Bool (and has-exit (<= exited observed)))
; 当前实现安装句柄同时写 done=false，只保留安装之后的退出。
(define-fun current-done () Bool (and exit-seen (> exited publish)))
(define-fun lost-exit () Bool (and exit-seen (< exited publish)))
(push)
(assert (distinct (distinct current-done exit-seen) lost-exit))
(check-sat)
(pop)
; 候选让安装句柄保留锁内已有的 done，之后的退出仍可置位。
(define-fun before-publish () Bool (and has-exit (< exited publish)))
(define-fun after-publish () Bool (and has-exit (> exited publish) (<= exited observed)))
(define-fun candidate-done () Bool (or before-publish after-publish))
(push)
(assert (distinct candidate-done exit-seen))
(check-sat)
(pop)
