//! Who may open a file on Windows. A new file gets the access list its folder hands down, which can let
//! in more people than the list of the file whose place it takes.
#![allow(unsafe_code)]

use std::fs::{File, OpenOptions};
use std::io;
use std::mem::{size_of, zeroed};
use std::os::windows::fs::OpenOptionsExt;
use std::os::windows::io::{AsRawHandle, FromRawHandle};
use std::path::Path;
use std::ptr::{from_mut, null_mut};
use std::slice;

use windows_sys::Win32::Foundation::{GENERIC_READ, GENERIC_WRITE, INVALID_HANDLE_VALUE};
use windows_sys::Win32::Security::{
    ACL, ACL_SIZE_INFORMATION, AclSizeInformation, DACL_SECURITY_INFORMATION, GetAclInformation,
    GetKernelObjectSecurity, GetSecurityDescriptorControl, GetSecurityDescriptorDacl,
    SE_DACL_AUTO_INHERIT_REQ, SE_DACL_AUTO_INHERITED, SE_DACL_PROTECTED, SECURITY_ATTRIBUTES,
    SECURITY_DESCRIPTOR_CONTROL, SetKernelObjectSecurity, SetSecurityDescriptorControl,
};
use windows_sys::Win32::Storage::FileSystem::{
    CREATE_NEW, CreateFileW, FILE_ATTRIBUTE_NORMAL, FILE_FLAG_BACKUP_SEMANTICS,
    FILE_FLAG_OPEN_REPARSE_POINT, FILE_READ_ATTRIBUTES, FILE_SHARE_DELETE, FILE_SHARE_READ,
    FILE_SHARE_WRITE, READ_CONTROL, WRITE_DAC,
};

use super::system::wide;
use crate::{check, if_there};

/// The access list of a file, in a security descriptor that holds nothing else. Windows wants it at an
/// address that four divides.
#[derive(Clone)]
pub struct Access(Vec<u32>);

impl Access {
    /// The list of the file at `path`. There is none to keep for a link, a folder or nothing, and none
    /// for a file that everyone may do everything with.
    pub fn at(path: &Path) -> io::Result<Option<Self>> {
        let mut options = OpenOptions::new();
        options.access_mode(READ_CONTROL | FILE_READ_ATTRIBUTES);
        options.custom_flags(FILE_FLAG_OPEN_REPARSE_POINT | FILE_FLAG_BACKUP_SEMANTICS);
        let read = || {
            let Some(file) = if_there(options.open(path))? else { return Ok(None) };
            if !file.metadata()?.is_file() {
                return Ok(None);
            }
            let access = Self::of(&file)?;
            Ok(access.entries()?.is_some().then_some(access))
        };
        read().map_err(during("read who may open the file"))
    }

    fn of(file: &File) -> io::Result<Self> {
        let handle = file.as_raw_handle();
        let mut size = 0;
        // SAFETY: a buffer of no bytes is never written to, and `size` outlives the call.
        unsafe {
            GetKernelObjectSecurity(handle, DACL_SECURITY_INFORMATION, null_mut(), 0, &raw mut size)
        };
        if size == 0 {
            return Err(io::Error::last_os_error());
        }
        let mut descriptor = vec![0u32; size.div_ceil(4) as usize];
        let buffer = descriptor.as_mut_ptr().cast();
        // SAFETY: the buffer holds at least `size` bytes.
        check(unsafe {
            GetKernelObjectSecurity(handle, DACL_SECURITY_INFORMATION, buffer, size, &raw mut size)
        })?;
        Ok(Self(descriptor))
    }

    /// Creates a file with this list, or with the one of its folder. It has the list before anyone can
    /// open it, and takes nothing from the folder until [`Access::keep`] says whether it does.
    pub fn create(path: &Path, access: Option<&Self>) -> io::Result<File> {
        let name = wide(path)?;
        let mut closed = access.cloned();
        let mut rights = GENERIC_READ | GENERIC_WRITE;
        if let Some(closed) = &mut closed {
            closed.set(SE_DACL_PROTECTED, SE_DACL_PROTECTED)?;
            rights |= WRITE_DAC;
        }
        let attributes = SECURITY_ATTRIBUTES {
            nLength: size_of::<SECURITY_ATTRIBUTES>() as u32,
            lpSecurityDescriptor: closed.as_mut().map_or(null_mut(), Self::descriptor),
            bInheritHandle: 0,
        };
        let share = FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE;
        // SAFETY: the name ends in a zero, and it and the descriptor outlive the call.
        let handle = unsafe {
            CreateFileW(
                name.as_ptr(),
                rights,
                share,
                &raw const attributes,
                CREATE_NEW,
                FILE_ATTRIBUTE_NORMAL,
                null_mut(),
            )
        };
        if handle == INVALID_HANDLE_VALUE {
            return Err(io::Error::last_os_error());
        }
        // SAFETY: the handle is open and nothing else owns it.
        Ok(unsafe { File::from_raw_handle(handle) })
    }

    /// Gives a file that [`Access::create`] made exactly this list, and fails when it has another then.
    pub fn keep(&self, file: &File) -> io::Result<()> {
        let mut wanted = self.clone();
        // Windows keeps the mark of an inherited list only for one that asks for it.
        if self.control()? & SE_DACL_AUTO_INHERITED != 0 {
            wanted.set(SE_DACL_AUTO_INHERIT_REQ, SE_DACL_AUTO_INHERIT_REQ)?;
        }
        let descriptor = wanted.descriptor();
        // SAFETY: the descriptor is whole and outlives the call.
        check(unsafe {
            SetKernelObjectSecurity(file.as_raw_handle(), DACL_SECURITY_INFORMATION, descriptor)
        })
        .and_then(
            |()| if Self::of(file)?.is(self)? { Ok(()) } else { Err(other("it is not kept")) },
        )
        .map_err(during("keep who may open the file"))
    }

    /// Whether both let the same people in, now and after a change of the folder.
    pub fn is(&self, other: &Self) -> io::Result<bool> {
        let is_closed = |access: &Self| access.control().map(|control| control & SE_DACL_PROTECTED);
        Ok(is_closed(self)? == is_closed(other)? && self.entries()? == other.entries()?)
    }

    /// Fails when the file at `replaced` has another list than the one at `staged`, which took it over.
    pub fn check_kept(staged: &Path, replaced: &Path) -> io::Result<()> {
        let Some(now) = Self::at(replaced)? else { return Ok(()) };
        match Self::at(staged)? {
            Some(staged) if staged.is(&now)? => Ok(()),
            Some(_) | None => Err(other("who may open the file changed in the meantime")),
        }
    }

    /// The entries of the list as Windows stores them, or `None` without a list.
    fn entries(&self) -> io::Result<Option<&[u8]>> {
        let (mut is_there, mut list, mut is_default) = (0, null_mut::<ACL>(), 0);
        // SAFETY: Windows wrote the descriptor, and the three results outlive the call.
        check(unsafe {
            GetSecurityDescriptorDacl(
                self.0.as_ptr().cast_mut().cast(),
                &raw mut is_there,
                &raw mut list,
                &raw mut is_default,
            )
        })?;
        if is_there == 0 || list.is_null() {
            return Ok(None);
        }
        // SAFETY: it is a structure of numbers, for which zero is a value.
        let mut size: ACL_SIZE_INFORMATION = unsafe { zeroed() };
        // SAFETY: the list lies in the descriptor, and the result has the size that is passed.
        check(unsafe {
            GetAclInformation(
                list,
                from_mut(&mut size).cast(),
                size_of::<ACL_SIZE_INFORMATION>() as u32,
                AclSizeInformation,
            )
        })?;
        // SAFETY: so many bytes of the list are in use, and it lives as long as `self`.
        let list = unsafe { slice::from_raw_parts(list.cast::<u8>(), size.AclBytesInUse as usize) };
        Ok(Some(list.get(size_of::<ACL>()..).unwrap_or_default()))
    }

    fn control(&self) -> io::Result<SECURITY_DESCRIPTOR_CONTROL> {
        let (mut control, mut revision) = (0, 0);
        let descriptor = self.0.as_ptr().cast_mut().cast();
        // SAFETY: Windows wrote the descriptor, and both results outlive the call.
        check(unsafe {
            GetSecurityDescriptorControl(descriptor, &raw mut control, &raw mut revision)
        })?;
        Ok(control)
    }

    fn set(
        &mut self,
        bits: SECURITY_DESCRIPTOR_CONTROL,
        to: SECURITY_DESCRIPTOR_CONTROL,
    ) -> io::Result<()> {
        // SAFETY: Windows wrote the descriptor, and nothing else refers to it.
        check(unsafe { SetSecurityDescriptorControl(self.descriptor(), bits, to) })
    }

    fn descriptor(&mut self) -> *mut core::ffi::c_void {
        self.0.as_mut_ptr().cast()
    }
}

fn other(why: &str) -> io::Error {
    io::Error::other(why)
}

/// Says what failed, since a file that can be read and written is refused here all the same.
fn during(what: &'static str) -> impl Fn(io::Error) -> io::Error {
    move |error| io::Error::new(error.kind(), format!("{what}: {error}"))
}

#[cfg(test)]
mod tests {
    #![allow(clippy::unwrap_used)]

    use std::fs;
    use std::io::ErrorKind;
    use std::path::PathBuf;

    use tempfile::TempDir;
    use windows_sys::Win32::Foundation::LocalFree;
    use windows_sys::Win32::Security::Authorization::{
        ConvertSecurityDescriptorToStringSecurityDescriptorW,
        ConvertStringSecurityDescriptorToSecurityDescriptorW, SDDL_REVISION_1,
    };
    use windows_sys::Win32::Security::SetFileSecurityW;

    use super::super::system::exchange;
    use super::super::{
        At, Change, Exchange, displaced_suffix, keep_copy, replace_checked, stage, write_private,
    };
    use super::*;

    /// Everyone may read what is new in the folder. Who is logged in may do everything.
    const FOLDER: &str = "D:P(A;OICI;FA;;;AU)(A;OICI;FR;;;WD)";
    const EVERYONE: &str = ";WD)";

    fn folder() -> (TempDir, PathBuf) {
        let folder = tempfile::tempdir().unwrap();
        set(folder.path(), FOLDER);
        let path = folder.path().join("settings.json");
        fs::write(&path, "mine").unwrap();
        assert!(list(&path).contains(EVERYONE), "{}", list(&path));
        (folder, path)
    }

    /// Sets just this list, without the entries that the folder would add.
    fn set(path: &Path, list: &str) {
        let text: Vec<u16> = list.encode_utf16().chain([0]).collect();
        let mut descriptor = null_mut();
        // SAFETY: the text ends in a zero, and the result is freed once, after its last use.
        unsafe {
            check(ConvertStringSecurityDescriptorToSecurityDescriptorW(
                text.as_ptr(),
                SDDL_REVISION_1,
                &raw mut descriptor,
                null_mut(),
            ))
            .unwrap();
            let name = wide(path).unwrap();
            let done = SetFileSecurityW(name.as_ptr(), DACL_SECURITY_INFORMATION, descriptor);
            check(done).unwrap();
            LocalFree(descriptor);
        }
    }

    /// The list of a file as text, with its marks for what comes from the folder.
    fn list(path: &Path) -> String {
        let mut access = Access::at(path).unwrap().unwrap();
        let (mut text, mut length) = (null_mut(), 0);
        // SAFETY: the text has `length` characters and is freed once, after it was copied.
        unsafe {
            check(ConvertSecurityDescriptorToStringSecurityDescriptorW(
                access.descriptor(),
                SDDL_REVISION_1,
                DACL_SECURITY_INFORMATION,
                &raw mut text,
                &raw mut length,
            ))
            .unwrap();
            let list = String::from_utf16(slice::from_raw_parts(text, length as usize)).unwrap();
            LocalFree(text.cast());
            list.trim_end_matches('\0').to_owned()
        }
    }

    #[test]
    fn a_new_version_and_a_copy_let_in_nobody_else() {
        for wanted in [
            "D:P(A;;FA;;;AU)",
            // It takes entries from a folder, and has none of this one, as after a move.
            "D:ARAI(A;;FR;;;BU)(A;ID;FA;;;AU)",
        ] {
            let (folder, path) = folder();
            set(&path, wanted);
            let before = list(&path);
            assert!(!before.contains(EVERYONE) && before.contains("(A;"), "{before}");

            let staged = stage(&path, b"new", 0o600).unwrap();
            assert_eq!(list(&staged), before, "before it has the name");
            drop(staged);
            let copy = keep_copy(&path, b"mine").unwrap();
            assert_eq!((fs::read(&copy).unwrap(), list(&copy)), (b"mine".to_vec(), before.clone()));
            replace_checked(&path, Some(b"mine"), b"new").unwrap();
            assert_eq!((fs::read(&path).unwrap(), list(&path)), (b"new".to_vec(), before.clone()));
            write_private(&path, b"newer").unwrap();
            assert_eq!((fs::read(&path).unwrap(), list(&path)), (b"newer".to_vec(), before));
            assert_eq!(fs::read_dir(folder.path()).unwrap().count(), 2);
        }
    }

    #[test]
    fn a_staged_file_is_closed_from_the_moment_it_is_created() {
        let (folder, path) = folder();
        set(&path, "D:ARAI(A;ID;FA;;;AU)");
        let access = Access::at(&path).unwrap();
        let staged = folder.path().join("staged");
        let _open = Access::create(&staged, access.as_ref()).unwrap();
        assert!(!list(&staged).contains(EVERYONE), "{}", list(&staged));
    }

    #[test]
    fn a_new_file_gets_the_list_of_its_folder() {
        let (folder, path) = folder();
        let new = folder.path().join("new.json");
        replace_checked(&new, None, b"new").unwrap();
        assert_eq!(list(&new), list(&path));
    }

    #[test]
    fn nothing_is_written_where_nobody_may_tell_who_opens_the_file() {
        let (folder, path) = folder();
        set(&path, "D:P(D;;RC;;;OW)(A;;FA;;;AU)");
        let refused = stage(&path, b"new", 0o600).unwrap_err();
        assert_eq!(refused.kind(), ErrorKind::PermissionDenied, "{refused}");
        assert!(refused.to_string().starts_with("read who may open the file: "), "{refused}");
        assert_eq!(fs::read_dir(folder.path()).unwrap().count(), 1);
    }

    #[test]
    fn a_file_that_is_closed_during_a_change_stays_closed() {
        let (folder, path) = folder();
        let staged = stage(&path, b"new", 0o600).unwrap();
        set(&path, "D:P(A;;FA;;;AU)");
        let before = list(&path);
        let change = Change { path: &path, new: b"new", suffix: displaced_suffix(&path, None) };
        let Exchange::Failed { staged, source } = exchange(staged, &change, At::Replaced) else {
            panic!("the new version took the place of the file")
        };
        assert!(source.to_string().contains("changed in the meantime"), "{source}");
        assert_eq!((fs::read(&path).unwrap(), list(&path)), (b"mine".to_vec(), before));
        drop(staged);
        assert_eq!(fs::read_dir(folder.path()).unwrap().count(), 1);
    }
}
