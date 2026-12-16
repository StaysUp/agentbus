package isolation

import "syscall"

func ctimeOf(st *syscall.Stat_t) int64   { return st.Ctim.Sec }
func ctimeNano(st *syscall.Stat_t) int64 { return st.Ctim.Nano() }
