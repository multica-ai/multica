//go:build darwin

package agent

import (
	"errors"
	"log/slog"
	"sort"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// macOS will not reveal the environment of its own platform binaries, so a
// detached /bin/sh loop or sleep carries the scope's value where no scan can
// read it, and once its parent exits nothing links it to the run. The lineage
// tracker records that link while the run goes on. Every followed process is
// watched with a kqueue NOTE_FORK; when one forks, the tracker lists the
// processes it has not seen yet and follows those whose parent it follows, or
// whose process group a followed process created (a tool command in a session
// of its own). The followed process can have exited by then: it is dropped
// only after the listing.
//
// The tracker only follows what it sees: a process that forks and exits
// before the next listing loses its children, unless they stay in a group a
// followed process created and has not yet been dropped.
type lineageTracker struct {
	once sync.Once
	kq   int
	err  error

	mu sync.Mutex
	// procs holds every live process being followed, by PID.
	procs map[int]lineageEntry
	// flushers wait for the next listing; see flushRunScopeLineage.
	flushers []chan struct{}

	// Owned by run.
	known  map[int]bool // every PID in the last listing
	listed time.Time
	relist bool
}

type lineageEntry struct {
	start uint64
	scope *runScope
}

// lineageBatch is the shortest interval between two listings. A build that
// forks thousands of processes a second gets one listing per interval rather
// than one per fork; a fork after a quiet spell is listed at once.
const lineageBatch = 5 * time.Millisecond

// lineageForget is how old a listing can be before its PIDs are read again.
const lineageForget = time.Second

// lineageFlush identifies the EVFILT_USER event that asks for a listing now.
const lineageFlush = 1

// lineageFlushWait bounds a flush, in case the tracker has stopped.
const lineageFlushWait = time.Second

var runScopeLineage lineageTracker

func (l *lineageTracker) init() error {
	l.once.Do(func() {
		l.kq, l.err = unix.Kqueue()
		if l.err != nil {
			return
		}
		unix.CloseOnExec(l.kq)
		flush := unix.Kevent_t{Ident: lineageFlush, Filter: unix.EVFILT_USER, Flags: unix.EV_ADD | unix.EV_CLEAR}
		if _, l.err = unix.Kevent(l.kq, []unix.Kevent_t{flush}, nil, nil); l.err != nil {
			_ = unix.Close(l.kq)
			return
		}
		// A scope rebuilt from a crash record looks here without init.
		l.mu.Lock()
		l.procs = make(map[int]lineageEntry)
		l.mu.Unlock()
		go l.run()
	})
	return l.err
}

var runScopeLineageWarning sync.Once

// trackRunScopeLineage starts following the scope's leader.
func trackRunScopeLineage(s *runScope) {
	if err := runScopeLineage.init(); err != nil {
		runScopeLineageWarning.Do(func() {
			s.logger.Warn("could not follow runtime processes; detached system tools they start may outlive their run", "error", err)
		})
		return
	}
	info, err := readLineageInfo(s.leader.PID)
	if err != nil || info.start != s.leader.Start {
		return
	}
	if _, err := runScopeLineage.follow(s, info); err != nil {
		runScopeLineage.unfollow(info.pid, info.start, err)
	}
	// Anything the leader forked before it was watched.
	if children, err := listLineagePIDs(procPPIDOnly, s.leader.PID); err == nil {
		for _, pid := range children {
			if child, err := readLineageInfo(pid); err == nil && child.ppid == info.pid && child.start >= info.start {
				if _, err := runScopeLineage.follow(s, child); err != nil {
					runScopeLineage.unfollow(child.pid, child.start, err)
				}
			}
		}
	}
}

// flushRunScopeLineage waits until the tracker has listed what the processes
// it follows have started so far. A stop calls it before its first scan: the
// shell of a command that detached a job and returned just before the run
// ended has usually exited by then, and only a listing links the job to the
// run.
func flushRunScopeLineage() {
	l := &runScopeLineage
	if l.init() != nil {
		return
	}
	done := make(chan struct{})
	l.mu.Lock()
	l.flushers = append(l.flushers, done)
	l.mu.Unlock()
	trigger := unix.Kevent_t{Ident: lineageFlush, Filter: unix.EVFILT_USER, Fflags: unix.NOTE_TRIGGER}
	if _, err := unix.Kevent(l.kq, []unix.Kevent_t{trigger}, nil, nil); err != nil {
		return
	}
	select {
	case <-done:
	case <-time.After(lineageFlushWait):
	}
}

// runScopeLineageOf returns the scope that started the process, if it was
// followed.
func runScopeLineageOf(pid int, start uint64) *runScope {
	l := &runScopeLineage
	l.mu.Lock()
	defer l.mu.Unlock()
	if e, ok := l.procs[pid]; ok && e.start == start {
		return e.scope
	}
	return nil
}

func (l *lineageTracker) run() {
	events := make([]unix.Kevent_t, 256)
	var exited []int
	for {
		var timeout *unix.Timespec
		if l.relist {
			ts := unix.NsecToTimespec(int64(lineageBatch))
			timeout = &ts
		}
		n, err := unix.Kevent(l.kq, nil, events, timeout)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			slog.Default().Warn("stopped following runtime processes", "error", err)
			return
		}
		list := n == 0 && l.relist
		exited = exited[:0]
		var flushed []chan struct{}
		note := func(events []unix.Kevent_t) {
			for _, ev := range events {
				if ev.Filter == unix.EVFILT_USER {
					l.mu.Lock()
					flushed = append(flushed, l.flushers...)
					l.flushers = nil
					l.mu.Unlock()
					continue
				}
				if ev.Fflags&unix.NOTE_FORK != 0 {
					list = true
				}
				if ev.Fflags&unix.NOTE_EXIT != 0 {
					exited = append(exited, int(ev.Ident))
				}
			}
		}
		note(events[:n])
		if flushed != nil {
			// What the followed processes did before the flush was asked
			// for is queued by now: take all of it, and list at once.
			for {
				m, err := unix.Kevent(l.kq, nil, events, &unix.Timespec{})
				if err != nil || m == 0 {
					break
				}
				note(events[:m])
			}
			list = true
		} else if list {
			if wait := lineageBatch - time.Since(l.listed); wait > 0 {
				time.Sleep(wait)
			}
		}
		if list {
			// A process followed just now may have forked before it was
			// watched; the next listing catches its children.
			l.relist = l.adoptNew()
			l.listed = time.Now()
		}
		for _, pid := range exited {
			l.exited(pid)
		}
		for _, done := range flushed {
			close(done)
		}
	}
}

// adoptNew lists the processes that appeared since the last listing and
// follows those whose parent is followed, or whose group a followed process
// created, oldest first so a new child of a new process is followed in the
// same pass. A shell that detached a job and exited has left the job with
// launchd as its parent, but in the shell's group. It reports whether it
// followed anything.
func (l *lineageTracker) adoptNew() bool {
	pids, err := listLineagePIDs(procAllPIDs, 0)
	if err != nil {
		return false
	}
	// After a quiet spell a PID in the last listing may name a new process.
	// It cannot within lineageForget: that would take the whole PID space.
	if time.Since(l.listed) > lineageForget {
		l.known = nil
	}
	next := make(map[int]bool, len(pids))
	var fresh []cursorUnixProcessInfo
	for _, pid := range pids {
		next[pid] = true
		if l.known[pid] {
			continue
		}
		// Another user's process is not readable and not ours.
		if info, err := readLineageInfo(pid); err == nil {
			fresh = append(fresh, info)
			// A followed process that had this PID before is gone, and so is
			// its group: neither links anything to its scope any more.
			l.mu.Lock()
			if e, ok := l.procs[pid]; ok && e.start < info.start {
				delete(l.procs, pid)
			}
			l.mu.Unlock()
		}
	}
	l.known = next
	sort.Slice(fresh, func(i, j int) bool { return fresh[i].start < fresh[j].start })
	followed := false
	type unwatched struct {
		pid   int
		start uint64
		err   error
	}
	var lost []unwatched
	for _, info := range fresh {
		l.mu.Lock()
		parent, ok := l.procs[info.ppid]
		if !ok || info.start < parent.start {
			// A group's ID is the PID of the process that created it, and
			// cannot be reused while the group has members.
			parent, ok = l.procs[info.pgid]
		}
		l.mu.Unlock()
		if !ok || info.start < parent.start {
			continue
		}
		added, err := l.follow(parent.scope, info)
		followed = followed || added
		if err != nil {
			lost = append(lost, unwatched{info.pid, info.start, err})
		}
	}
	// Only now: a process that exited, still a zombie in this listing, links
	// the processes listed after it.
	for _, p := range lost {
		l.unfollow(p.pid, p.start, p.err)
	}
	return followed
}

// follow records info as one of s's processes and watches it. It reports
// whether the process was new. One that could not be watched is the caller's
// to unfollow, with the error. info may be out of date: a newer process
// recorded under the PID since it was read stays.
func (l *lineageTracker) follow(s *runScope, info cursorUnixProcessInfo) (added bool, err error) {
	l.mu.Lock()
	if e, ok := l.procs[info.pid]; ok && e.start >= info.start {
		l.mu.Unlock()
		return false, nil
	}
	l.procs[info.pid] = lineageEntry{start: info.start, scope: s}
	l.mu.Unlock()
	return true, l.watch(info.pid)
}

// watch asks for a process's forks and exit. It fails with ESRCH once the
// process has begun to exit.
func (l *lineageTracker) watch(pid int) error {
	_, err := unix.Kevent(l.kq, []unix.Kevent_t{{
		Ident:  uint64(pid),
		Filter: unix.EVFILT_PROC,
		Flags:  unix.EV_ADD | unix.EV_CLEAR,
		Fflags: unix.NOTE_FORK | unix.NOTE_EXIT,
	}}, nil, nil)
	return err
}

// exited handles an exit report, which names only a PID. Reading the process
// cannot tell whether it is the one that exited: the report comes slightly
// before a process reads as gone, and an entry kept then would stay for good
// and claim whatever is given the PID next. Watching it again can: that fails
// for a process that is exiting, so one that can be watched is a newer process
// with the same PID, and stays if it is the one on record.
func (l *lineageTracker) exited(pid int) {
	l.mu.Lock()
	e, ok := l.procs[pid]
	l.mu.Unlock()
	if !ok {
		return
	}
	err := l.watch(pid)
	if err == nil {
		var info cursorUnixProcessInfo
		if info, err = readLineageInfo(pid); err == nil {
			if info.start == e.start {
				return
			}
			err = unix.ESRCH
		}
	}
	l.unfollow(pid, e.start, err)
}

// unfollow drops a process that could not be watched or identified. Its exit
// could go unnoticed, so its PID must not link anything to the scope from here on.
// Unless it is gone (ESRCH), the scope keeps its identity, to stop it with the
// rest.
func (l *lineageTracker) unfollow(pid int, start uint64, err error) {
	l.mu.Lock()
	e, ok := l.procs[pid]
	ok = ok && e.start == start
	if ok {
		delete(l.procs, pid)
	}
	l.mu.Unlock()
	if ok && !errors.Is(err, unix.ESRCH) {
		e.scope.keepUnwatched(ProcessIdentity{PID: pid, Start: start})
	}
}

const (
	procAllPIDs  = 1
	procPPIDOnly = 6
)

// listLineagePIDs is proc_listpids: every process, or ppid's children.
func listLineagePIDs(kind, arg int) ([]int, error) {
	const procInfoCallListPIDs = 1
	buf := make([]int32, 1024)
	for {
		n, _, errno := syscall.Syscall6(unix.SYS_PROC_INFO, procInfoCallListPIDs, uintptr(kind), uintptr(arg), 0,
			uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*4))
		if errno != 0 {
			return nil, errno
		}
		count := int(n) / 4
		if count < len(buf) {
			pids := make([]int, 0, count)
			for _, pid := range buf[:count] {
				if pid > 0 {
					pids = append(pids, int(pid))
				}
			}
			return pids, nil
		}
		buf = make([]int32, len(buf)*2)
	}
}

// readLineageInfo is readCursorUnixProcessInfo through proc_pidinfo
// (PROC_PIDTBSDINFO), which costs a fraction of the kern.proc.pid sysctl on a
// path that runs for every new process.
func readLineageInfo(pid int) (cursorUnixProcessInfo, error) {
	var bsd struct {
		flags, status, xstatus, pid, ppid  uint32
		uid, gid, ruid, rgid, svuid, svgid uint32
		_                                  uint32
		comm                               [16]byte
		name                               [32]byte
		nfiles, pgid, pjobc, tdev, tpgid   uint32
		nice                               int32
		startSec, startUsec                uint64
	}
	const procInfoCallPIDInfo, procPIDTBSDInfo = 2, 3
	// arg=1 includes unreaped zombies.
	n, _, errno := syscall.Syscall6(unix.SYS_PROC_INFO, procInfoCallPIDInfo, uintptr(pid), procPIDTBSDInfo, 1,
		uintptr(unsafe.Pointer(&bsd)), unsafe.Sizeof(bsd))
	if errno != 0 {
		return cursorUnixProcessInfo{}, errno
	}
	if n != unsafe.Sizeof(bsd) {
		return cursorUnixProcessInfo{}, errCursorBackgroundProcessIdentity
	}
	return cursorUnixProcessInfo{
		pid:    int(bsd.pid),
		ppid:   int(bsd.ppid),
		pgid:   int(bsd.pgid),
		start:  bsd.startSec*1_000_000 + bsd.startUsec,
		zombie: bsd.status == cursorDarwinZombieState,
	}, nil
}
