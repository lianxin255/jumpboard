; 启用的单条规则，协议限定为 TCP、UDP、HTTP、HTTPS。
; 比较应用 Spec 与 NginxExportReport 中主 server 的 listen，0 表示省略。
; 不建模重定向 server、证书、端口占用和实际绑定。
(set-logic ALL)
(declare-datatypes () ((Protocol TCP UDP HTTP HTTPS)))
(declare-const proto Protocol)
(declare-const port Int)
(define-fun stream () Bool (or (= proto TCP) (= proto UDP)))
(define-fun valid ((p Int)) Bool (and (<= 1 p) (<= p 65535)))
(define-fun effective () Int
  (ite (distinct port 0) port (ite stream 0 (ite (= proto HTTPS) 443 80))))
(define-fun exported () Int
  (ite (= effective 0) 0
    (ite stream (ite (valid effective) effective 0)
      (ite (= proto HTTP) (ite (valid effective) effective 80) effective))))
; 所有非零越界端口在 TCP/UDP/HTTP 上都有分歧；HTTPS 会原样写出越界值。
(define-fun out-of-range () Bool (and (distinct port 0) (not (valid port))))
(push)
(assert (distinct (distinct effective exported) (and out-of-range (distinct proto HTTPS))))
(check-sat)
(pop)
(assert (distinct (and (distinct exported 0) (not (valid exported)))
                  (and out-of-range (= proto HTTPS))))
(check-sat)
