//! The pipes to and from a program. The threads that move their bytes end once they are told to,
//! since a process the program left behind can hold the other end for as long as it likes.

pub use system::{Pipe, Raw, Stop, Stopped, merged, stop};

/// What a pipe has without waiting for more.
pub enum Now {
    Read(usize),
    Empty,
    /// Nobody has the other end any more, and all of it was read.
    Ended,
}

#[cfg(unix)]
mod system {
    use std::io::{self, PipeReader, PipeWriter, pipe};
    use std::os::fd::OwnedFd;
    use std::process::Stdio;
    use std::sync::Arc;

    use rustix::event::{PollFd, PollFlags, poll};
    use rustix::io::{Errno, ioctl_fionbio, read, write};

    use super::Now;

    pub type Raw = OwnedFd;

    /// Ends every wait for a pipe that has its [`Stopped`] when it is dropped.
    pub struct Stop(PipeWriter);

    #[derive(Clone)]
    pub struct Stopped(Arc<PipeReader>);

    pub fn stop() -> io::Result<(Stop, Stopped)> {
        let (told, tells) = pipe()?;
        Ok((Stop(tells), Stopped(Arc::new(told))))
    }

    impl Drop for Stop {
        fn drop(&mut self) {
            // Nobody reads the byte, so every wait sees it. Closing alone would not do while a
            // process forked at this moment still has a copy.
            let _ = write(&self.0, b".");
        }
    }

    /// This process's end of a pipe.
    pub struct Pipe(OwnedFd);

    impl Pipe {
        pub fn of(raw: Raw) -> io::Result<Self> {
            ioctl_fionbio(&raw, true)?;
            Ok(Self(raw))
        }

        /// How much was read, or `None` at the end and once stopped.
        pub fn read(&self, buffer: &mut [u8], stopped: &Stopped) -> Option<usize> {
            let read = self.moved(PollFlags::IN, stopped, || read(&self.0, &mut *buffer))?;
            (read > 0).then_some(read)
        }

        pub fn read_now(&self, buffer: &mut [u8]) -> Now {
            loop {
                return match read(&self.0, &mut *buffer) {
                    Ok(0) => Now::Ended,
                    Ok(read) => Now::Read(read),
                    Err(Errno::INTR) => continue,
                    Err(Errno::AGAIN) => Now::Empty,
                    Err(_) => Now::Ended,
                };
            }
        }

        /// How much was written, or `None` when nobody reads any more and once stopped.
        pub fn write(&self, bytes: &[u8], stopped: &Stopped) -> Option<usize> {
            self.moved(PollFlags::OUT, stopped, || write(&self.0, bytes))
        }

        fn moved(
            &self,
            ready: PollFlags,
            stopped: &Stopped,
            mut act: impl FnMut() -> Result<usize, Errno>,
        ) -> Option<usize> {
            loop {
                let mut waits =
                    [PollFd::new(&*stopped.0, PollFlags::IN), PollFd::new(&self.0, ready)];
                match poll(&mut waits, None) {
                    Err(Errno::INTR) => continue,
                    Err(_) => return None,
                    Ok(_) if !waits[0].revents().is_empty() => return None,
                    Ok(_) => {}
                }
                match act() {
                    Err(Errno::INTR | Errno::AGAIN) => {}
                    done => return done.ok(),
                }
            }
        }
    }

    /// One pipe for both outputs of a program: this process's end, and the program's two.
    pub fn merged() -> io::Result<(Raw, Stdio, Stdio)> {
        let (ours, theirs) = pipe()?;
        Ok((ours.into(), theirs.try_clone()?.into(), theirs.into()))
    }
}

#[cfg(windows)]
mod system {
    #![allow(unsafe_code)]

    use std::fs::OpenOptions;
    use std::hash::{BuildHasher, RandomState};
    use std::io;
    use std::os::windows::io::{AsRawHandle, FromRawHandle, OwnedHandle};
    use std::process::Stdio;
    use std::ptr::{null, null_mut};
    use std::sync::Arc;

    use windows_sys::Win32::Foundation::{
        ERROR_IO_PENDING, HANDLE, INVALID_HANDLE_VALUE, WAIT_OBJECT_0,
    };
    use windows_sys::Win32::Storage::FileSystem::{
        FILE_FLAG_FIRST_PIPE_INSTANCE, FILE_FLAG_OVERLAPPED, PIPE_ACCESS_INBOUND, ReadFile,
        WriteFile,
    };
    use windows_sys::Win32::System::IO::{CancelIoEx, GetOverlappedResult, OVERLAPPED};
    use windows_sys::Win32::System::Pipes::{
        CreateNamedPipeW, PIPE_REJECT_REMOTE_CLIENTS, PIPE_TYPE_BYTE, PeekNamedPipe,
    };
    use windows_sys::Win32::System::Threading::{
        CreateEventW, INFINITE, SetEvent, WaitForMultipleObjects, WaitForSingleObject,
    };

    use super::Now;

    pub type Raw = OwnedHandle;

    /// Ends every wait for a pipe that has its [`Stopped`] when it is dropped.
    pub struct Stop(Stopped);

    #[derive(Clone)]
    pub struct Stopped(Arc<OwnedHandle>);

    pub fn stop() -> io::Result<(Stop, Stopped)> {
        let stopped = Stopped(Arc::new(event()?));
        Ok((Stop(stopped.clone()), stopped))
    }

    impl Drop for Stop {
        fn drop(&mut self) {
            // SAFETY: the event is open.
            unsafe { SetEvent(self.0.0.as_raw_handle()) };
        }
    }

    impl Stopped {
        fn is_set(&self) -> bool {
            // SAFETY: the event is open.
            unsafe { WaitForSingleObject(self.0.as_raw_handle(), 0) == WAIT_OBJECT_0 }
        }
    }

    /// An event that stays set.
    fn event() -> io::Result<OwnedHandle> {
        // SAFETY: the attributes and the name may be null.
        let event = unsafe { CreateEventW(null(), 1, 0, null()) };
        if event.is_null() {
            return Err(io::Error::last_os_error());
        }
        // SAFETY: the handle is new and nothing else owns it.
        Ok(unsafe { OwnedHandle::from_raw_handle(event) })
    }

    /// This process's end of a pipe, which was opened for overlapped use, as those of
    /// [`Stdio::piped`] are.
    pub struct Pipe {
        pipe: OwnedHandle,
        done: OwnedHandle,
    }

    impl Pipe {
        pub fn of(raw: Raw) -> io::Result<Self> {
            Ok(Self { pipe: raw, done: event()? })
        }

        /// How much was read, or `None` at the end and once stopped.
        pub fn read(&self, buffer: &mut [u8], stopped: &Stopped) -> Option<usize> {
            let (at, room) = (buffer.as_mut_ptr(), length(buffer.len()));
            // SAFETY: the buffer has that much room, and moved returns only when the read is over.
            self.moved(Some(stopped), |pipe, state| unsafe {
                ReadFile(pipe, at, room, null_mut(), state)
            })
        }

        pub fn read_now(&self, buffer: &mut [u8]) -> Now {
            let pipe = self.pipe.as_raw_handle();
            let mut present = 0;
            // SAFETY: the pipe is open, and only the count of what it holds is asked for.
            let peeked =
                unsafe { PeekNamedPipe(pipe, null_mut(), 0, null_mut(), &mut present, null_mut()) };
            if peeked == 0 {
                return Now::Ended;
            }
            if present == 0 {
                return Now::Empty;
            }
            let (at, room) = (buffer.as_mut_ptr(), length(buffer.len()));
            // SAFETY: as in read. It does not wait, since the pipe holds something.
            let read = self
                .moved(None, |pipe, state| unsafe { ReadFile(pipe, at, room, null_mut(), state) });
            read.map_or(Now::Ended, Now::Read)
        }

        /// How much was written, or `None` when nobody reads any more and once stopped.
        pub fn write(&self, bytes: &[u8], stopped: &Stopped) -> Option<usize> {
            let (at, count) = (bytes.as_ptr(), length(bytes.len()));
            // SAFETY: there are that many bytes, and moved returns only when the write is over.
            self.moved(Some(stopped), |pipe, state| unsafe {
                WriteFile(pipe, at, count, null_mut(), state)
            })
        }

        fn moved(
            &self,
            stopped: Option<&Stopped>,
            begin: impl FnOnce(HANDLE, *mut OVERLAPPED) -> i32,
        ) -> Option<usize> {
            if stopped.is_some_and(Stopped::is_set) {
                return None;
            }
            let pipe = self.pipe.as_raw_handle();
            let mut state =
                OVERLAPPED { hEvent: self.done.as_raw_handle(), ..OVERLAPPED::default() };
            let state = &raw mut state;
            if begin(pipe, state) == 0 {
                if io::Error::last_os_error().raw_os_error() != Some(ERROR_IO_PENDING as i32) {
                    return None;
                }
                if let Some(stopped) = stopped {
                    let either = [stopped.0.as_raw_handle(), self.done.as_raw_handle()];
                    // SAFETY: both events are open, and the state lives until the operation is over.
                    unsafe {
                        if WaitForMultipleObjects(2, either.as_ptr(), 0, INFINITE)
                            != WAIT_OBJECT_0 + 1
                        {
                            CancelIoEx(pipe, state);
                        }
                    }
                }
            }
            let mut count = 0;
            // SAFETY: the pipe is open and the state is that of the operation begun on it. This waits
            // until the operation is over, also when it was cancelled.
            let done = unsafe { GetOverlappedResult(pipe, state, &mut count, 1) };
            (done != 0).then_some(count as usize)
        }
    }

    fn length(bytes: usize) -> u32 {
        u32::try_from(bytes).unwrap_or(u32::MAX)
    }

    /// One pipe for both outputs of a program: this process's end, and the program's two. The pipes of
    /// [`io::pipe`] cannot be read in a way that stops.
    pub fn merged() -> io::Result<(Raw, Stdio, Stdio)> {
        const SIZE: u32 = 64 * 1024;
        let number = RandomState::new().hash_one(std::process::id());
        let name = format!(r"\\.\pipe\aqt-rig-{}-{number:016x}", std::process::id());
        let wide: Vec<u16> = name.encode_utf16().chain([0]).collect();
        // SAFETY: the name ends in a zero and outlives the call, and the attributes may be null.
        let ours = unsafe {
            CreateNamedPipeW(
                wide.as_ptr(),
                PIPE_ACCESS_INBOUND | FILE_FLAG_FIRST_PIPE_INSTANCE | FILE_FLAG_OVERLAPPED,
                PIPE_TYPE_BYTE | PIPE_REJECT_REMOTE_CLIENTS,
                1,
                SIZE,
                SIZE,
                0,
                null(),
            )
        };
        if ours == INVALID_HANDLE_VALUE {
            return Err(io::Error::last_os_error());
        }
        // SAFETY: the handle is new and nothing else owns it.
        let ours = unsafe { OwnedHandle::from_raw_handle(ours) };
        let theirs = OpenOptions::new().write(true).open(name)?;
        Ok((ours, theirs.try_clone()?.into(), theirs.into()))
    }
}
