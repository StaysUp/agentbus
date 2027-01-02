#include "textflag.h"

// The two libSystem calls of load_darwin.go, and where Go finds them.

TEXT libc_mach_host_self_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_mach_host_self(SB)
GLOBL	·machHostSelfAddr(SB), RODATA, $8
DATA	·machHostSelfAddr(SB)/8, $libc_mach_host_self_trampoline<>(SB)

TEXT libc_host_statistics64_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_host_statistics64(SB)
GLOBL	·hostStatistics64Addr(SB), RODATA, $8
DATA	·hostStatistics64Addr(SB)/8, $libc_host_statistics64_trampoline<>(SB)
