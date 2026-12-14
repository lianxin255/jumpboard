; 工作区切换时，屏上显示的筛选必须属于当前工作区。
; 用不同整数表示场景；-1 表示没有显示筛选。只描述 UI 状态，
; 不假设网络请求可以撤回，切回同名场景也可能已有新版规则。
(set-logic QF_LIA)
(define-fun valid ((active Int) (owner Int)) Bool
  (or (= owner (- 1)) (= owner active)))

; 现有实现的两个确定见证：从 0 切到 1，保留已落地的结果；
; 或先清掉结果，随后把 0 发出的回复直接显示在 1。
(define-fun switch-current ((oldOwner Int)) Int oldOwner)
(define-fun land-current ((requestOwner Int)) Int requestOwner)
(push)
(assert (valid 1 (switch-current 0)))
(check-sat)
(pop)
(push)
(assert (valid 1 (land-current 0)))
(check-sat)
(pop)

; 修复合同的归纳步。场景切换或数据重置更新代号并清空筛选，
; 回包只能提交到相同场景与相同代号。此处验证合同，尚未部署。
(declare-const active Int)
(declare-const owner Int)
(declare-const next Int)
(declare-const generation Int)
(declare-const requestScene Int)
(declare-const requestGen Int)
(assert (and (>= active 0) (>= next 0) (>= requestScene 0) (valid active owner)))
(define-fun accept () Bool (and (= active requestScene) (= generation requestGen)))
(define-fun landed () Int (ite accept requestScene owner))
(push)
(assert (not (valid next (- 1))))
(check-sat)
(pop)
(push)
(assert (not (valid active landed)))
(check-sat)
(pop)
; 即使切走后回到同一场景，旧代号的回复也不能覆盖当前选择。
(assert (< requestGen generation))
(assert (distinct landed owner))
(check-sat)
