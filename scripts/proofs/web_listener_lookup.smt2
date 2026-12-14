; Apply stores an HTTP(S) server under its protocol, port and empty upstream.
; A successful bind gives at most one web server per port.
(set-logic ALL)
(declare-datatypes () ((Proto HTTP HTTPS TCP UDP Redirect Other)))
(declare-fun running (Proto Int String) Bool)
(declare-const port Int)
(define-fun web ((p Proto)) Bool (or (= p HTTP) (= p HTTPS)))
(assert (forall ((p Proto) (a Int) (u String))
  (=> (and (web p) (running p a u)) (= u ""))))
(define-fun scanned () Bool
  (exists ((p Proto) (u String)) (and (web p) (running p port u))))
(define-fun indexed () Bool (or (running HTTP port "") (running HTTPS port "")))
(push)
(assert (distinct scanned indexed))
(check-sat)
(pop)
; With exclusive binding, lookup returns the same key the scan found.
(assert (not (and (running HTTP port "") (running HTTPS port ""))))
(declare-const found Proto)
(declare-const backend String)
(assert (and (web found) (running found port backend)))
(assert (distinct found (ite (running HTTP port "") HTTP HTTPS)))
(check-sat)
