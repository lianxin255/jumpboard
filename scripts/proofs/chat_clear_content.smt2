; 任取清空前的一行，按会话归属和消息/草稿种类观察它是否仍存在。
; clear 阻止本 App 并发修改；不建模外部连接写入、进程崩溃或磁盘损坏。
; 失败点分别为删除消息、删除草稿、提交。界面在方法返回后观察。
(set-logic QF_UF)
(declare-const present Bool)
(declare-const own Bool)
(declare-const is-turn Bool)
(declare-const turns-ok Bool)
(declare-const drafts-ok Bool)
(declare-const commit-ok Bool)
(define-fun success () Bool (and turns-ok drafts-ok commit-ok))
(define-fun remove-owned ((p Bool)) Bool (and p (not own)))
(define-fun apply-clear ((p Bool) (ok Bool)) Bool (ite ok (remove-owned p) p))
; 在两次删除均执行后提交；回滚恢复该行的初始状态。
(define-fun staged () Bool
  (and present (not (and own is-turn turns-ok))
               (not (and own (not is-turn) turns-ok drafts-ok))))
(define-fun durable () Bool (ite success staged present))
; 在入口处工作集和视图一致，成功后清空当前会话的所有类别，
; 错误保留旧视图。每个成员的持久化和返回时视图仍一致。
(push)
(assert (distinct durable (apply-clear present success)))
(check-sat)
(pop)
; 重试成功，不论首次结果如何，最终与一次成功清空相同。
(push)
(assert (distinct (apply-clear durable true) (remove-owned present)))
(check-sat)
(pop)
; 现行两次独立提交：删除消息已成功，删除草稿失败。
; 原来存在的本会话消息从数据库消失，错误返回使界面保留该消息。
(define-fun separate-commits () Bool
  (and present (not (and own is-turn turns-ok))
               (not (and own (not is-turn) turns-ok drafts-ok))))
(push)
(assert (and present own is-turn turns-ok (not drafts-ok)))
(assert (= separate-commits (apply-clear present false)))
(check-sat)
(pop)
; 现行成功路径没有清空恢复草稿的内存缓存。任取一条这样的草稿。
(push)
(assert (and present own (not is-turn) success))
(assert (= separate-commits present))
(check-sat)
(pop)
