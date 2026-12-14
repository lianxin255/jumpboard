; What Open does to the frame bits of a Unix serial port's cflag, for
; every state a previous program could leave behind. "after" is what the
; candidate writes: turn off what raw mode names and the second stop
; bit, then force eight data bits. The bits raw mode does not name —
; reading enabled, hang-up on close, the local line, flow control — are
; the device's to keep.
;
; Only cflag is modelled. The rate, the other three flag words and
; VMIN/VTIME are checked by the Go property tests in internal/serial
; alone; Linux's setSpeed moves cflag bits that lie outside the frame,
; so "everything outside the frame is the device's" is a statement about
; raw mode alone, not about the whole of Open.
; Constants are from <sys/termios.h> of each system; x/sys spells them
; under the same names.
(set-logic QF_BV)

; Nothing is stated over a free mask. "word & ~off & off is zero" and
; "word & ~off & ~off is word & ~off" hold for every mask, so they would
; hold of a wrong one too; every obligation below is tied to a constant
; of a platform.

; --- Darwin: CSIZE #x300, CS8 #x300, CSTOPB #x400, PARENB #x1000 ---
(declare-const darwin-before (_ BitVec 32))
(define-fun darwin-frame () (_ BitVec 32) #x00001700)
(define-fun darwin-after () (_ BitVec 32)
  (bvor (bvand darwin-before (bvnot darwin-frame)) #x00000300))
; Eight data bits.
(push 1)
(assert (not (= (bvand darwin-after #x00000300) #x00000300)))
(check-sat)
(pop 1)
; No parity.
(push 1)
(assert (not (= (bvand darwin-after #x00001000) #x00000000)))
(check-sat)
(pop 1)
; One stop bit.
(push 1)
(assert (not (= (bvand darwin-after #x00000400) #x00000000)))
(check-sat)
(pop 1)
; Everything outside the frame is the device's.
(push 1)
(assert (not (= (bvand darwin-after (bvnot darwin-frame))
                 (bvand darwin-before (bvnot darwin-frame)))))
(check-sat)
(pop 1)
; The code as it is does not name CSTOPB: no device that came with two
; stop bits leaves with one.
(define-fun darwin-as-is () (_ BitVec 32)
  (bvor (bvand darwin-before #xffffecff) #x00000300))
(push 1)
(assert (= (bvand darwin-before #x00000400) #x00000400))
(assert (= (bvand darwin-as-is #x00000400) #x00000000))
(check-sat)
(pop 1)

; --- Linux: CSIZE #x30, CS8 #x30, CSTOPB #x40, PARENB #x100 ---
(declare-const linux-before (_ BitVec 32))
(define-fun linux-frame () (_ BitVec 32) #x00000170)
(define-fun linux-after () (_ BitVec 32)
  (bvor (bvand linux-before (bvnot linux-frame)) #x00000030))
(push 1)
(assert (not (= (bvand linux-after #x00000030) #x00000030)))
(check-sat)
(pop 1)
(push 1)
(assert (not (= (bvand linux-after #x00000100) #x00000000)))
(check-sat)
(pop 1)
(push 1)
(assert (not (= (bvand linux-after #x00000040) #x00000000)))
(check-sat)
(pop 1)
(push 1)
(assert (not (= (bvand linux-after (bvnot linux-frame))
                 (bvand linux-before (bvnot linux-frame)))))
(check-sat)
(pop 1)
(define-fun linux-as-is () (_ BitVec 32)
  (bvor (bvand linux-before #xfffffecf) #x00000030))
(push 1)
(assert (= (bvand linux-before #x00000040) #x00000040))
(assert (= (bvand linux-as-is #x00000040) #x00000000))
(check-sat)
(pop 1)
