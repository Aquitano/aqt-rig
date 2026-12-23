//! Which config repo a command works on.

use std::path::{Path, PathBuf};

use rig_native::links;

use crate::machine::{Machine, machine_file};
use crate::rig_file::has_rig_file;

/// The config repo a command works on.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Repo {
    pub path: PathBuf,
    pub named_by: NamedBy,
    /// The nearest config folder that was passed over, since the user may not own it.
    pub skipped: Option<PathBuf>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum NamedBy {
    Flag,
    Environment,
    /// It is the current folder or one above it, and not the one the machine remembers.
    Folder,
    Machine,
    /// `~/.dotfiles` holds it.
    Dotfiles,
}

/// Where a command looks for the repo.
#[derive(Clone, Copy, Debug)]
pub struct Search<'a> {
    /// What `--repo` says.
    pub flag: Option<&'a Path>,
    /// What `AQT_RIG_REPO` says.
    pub environment: Option<&'a Path>,
    pub current_folder: Option<&'a Path>,
    pub machine: &'a Machine,
    pub home: &'a Path,
}

#[derive(Clone, Debug, PartialEq, Eq, thiserror::Error)]
pub enum FindRepoError {
    /// A folder somebody named holds no repo.
    #[error("{by} names {}, which has no rig.yaml", .folder.display())]
    NoRigFile { by: String, folder: PathBuf },
    #[error(
        "found no config repository: skipped a folder because ownership could not be confirmed"
    )]
    NotOwned { skipped: PathBuf },
    #[error(
        "found no config repository: {looked}\ncreate one with aqt-rig new <dir>, or name one with --repo <dir>"
    )]
    None { looked: String },
}

impl Repo {
    /// Whether the user chose it. aqt-rig starts none of the programs that a repo names which it only
    /// found around the current folder.
    pub fn is_chosen(&self) -> bool {
        match self.named_by {
            NamedBy::Flag | NamedBy::Environment | NamedBy::Machine | NamedBy::Dotfiles => true,
            NamedBy::Folder => false,
        }
    }
}

impl Search<'_> {
    /// Finds the repo that a command reads: the one a flag or the environment names, else the nearest
    /// one around the current folder that the user owns, else the one the machine remembers, else
    /// `~/.dotfiles`.
    pub fn find(&self) -> Result<Repo, FindRepoError> {
        self.find_owned(owner::is_user)
    }

    fn find_owned(&self, is_user: impl Fn(&Path) -> bool) -> Result<Repo, FindRepoError> {
        if let Some(flag) = self.flag {
            return self.named(flag, NamedBy::Flag, "--repo".into());
        }
        if let Some(environment) = self.environment {
            return self.named(environment, NamedBy::Environment, "AQT_RIG_REPO".into());
        }
        let mut skipped = None;
        for folder in self.current_folder.iter().flat_map(|folder| folder.ancestors()) {
            if folder.as_os_str().is_empty() || !has_rig_file(folder) {
                continue;
            }
            if is_user(folder) {
                let named_by = self.who_names(folder);
                return Ok(Repo { path: folder.into(), named_by, skipped });
            }
            skipped.get_or_insert_with(|| folder.into());
        }
        if let Some(repo) = &self.machine.repo {
            let by = machine_file(self.home).display().to_string();
            return self.named(repo, NamedBy::Machine, by).map(|repo| Repo { skipped, ..repo });
        }
        let dotfiles = self.home.join(".dotfiles");
        if has_rig_file(&dotfiles) {
            return Ok(Repo { path: dotfiles, named_by: NamedBy::Dotfiles, skipped });
        }
        if let Some(skipped) = skipped {
            return Err(FindRepoError::NotOwned { skipped });
        }
        let dotfiles = dotfiles.display();
        let looked = match self.current_folder {
            Some(folder) => format!(
                "no rig.yaml in {} or a folder above it, and none in {dotfiles}",
                folder.display()
            ),
            None => format!("no rig.yaml in {dotfiles}"),
        };
        Err(FindRepoError::None { looked })
    }

    /// Where a command writes a repo that need not exist yet.
    pub fn new_repo(&self) -> PathBuf {
        let named = self.flag.or(self.environment).or(self.machine.repo.as_deref());
        named.map_or_else(|| self.home.join(".dotfiles"), |path| expand_home(path, self.home))
    }

    fn named(&self, path: &Path, named_by: NamedBy, by: String) -> Result<Repo, FindRepoError> {
        let path = expand_home(path, self.home);
        let folder = links::clean(&std::path::absolute(&path).unwrap_or(path));
        if has_rig_file(&folder) {
            Ok(Repo { path: folder, named_by, skipped: None })
        } else {
            Err(FindRepoError::NoRigFile { by, folder })
        }
    }

    fn who_names(&self, folder: &Path) -> NamedBy {
        let (remembered, named_by) = match &self.machine.repo {
            Some(repo) => (expand_home(repo, self.home), NamedBy::Machine),
            None => (self.home.join(".dotfiles"), NamedBy::Dotfiles),
        };
        if same_folder(folder, &remembered) { named_by } else { NamedBy::Folder }
    }
}

/// Whether two paths lead to one folder that exists.
pub fn same_folder(a: &Path, b: &Path) -> bool {
    let (a, b) = (links::resolve(a), links::resolve(b));
    a.is_ok_and(|a| b.is_ok_and(|b| links::same_path(&a, &b)))
}

/// Gives a path that starts with `~` its place in the home folder.
pub fn expand_home(path: &Path, home: &Path) -> PathBuf {
    match path.strip_prefix("~") {
        Ok(rest) if rest.as_os_str().is_empty() => home.into(),
        Ok(rest) => links::clean(&home.join(rest)),
        Err(_) => path.into(),
    }
}

/// Whether the user owns a folder, as Git's safe.directory asks it.
#[cfg(unix)]
mod owner {
    use std::os::unix::fs::MetadataExt;
    use std::path::Path;

    pub fn is_user(folder: &Path) -> bool {
        folder.metadata().is_ok_and(|found| found.uid() == rustix::process::geteuid().as_raw())
    }
}

#[cfg(windows)]
#[allow(unsafe_code, reason = "only the Windows API tells who owns a folder")]
mod owner {
    use std::os::windows::ffi::OsStrExt;
    use std::path::Path;
    use std::ptr::null_mut;

    use windows_sys::Win32::Foundation::{CloseHandle, HANDLE, LocalFree};
    use windows_sys::Win32::Security::Authorization::{GetNamedSecurityInfoW, SE_FILE_OBJECT};
    use windows_sys::Win32::Security::{
        CheckTokenMembership, EqualSid, GetTokenInformation, IsWellKnownSid,
        OWNER_SECURITY_INFORMATION, PSECURITY_DESCRIPTOR, PSID, TOKEN_QUERY, TOKEN_USER, TokenUser,
        WinBuiltinAdministratorsSid,
    };
    use windows_sys::Win32::System::Threading::{GetCurrentProcess, OpenProcessToken};

    /// An elevated process gives what it creates to the Administrators group, so a member of that
    /// group owns it too.
    pub fn is_user(folder: &Path) -> bool {
        let path: Vec<u16> = folder.as_os_str().encode_wide().chain([0]).collect();
        let mut owner: PSID = null_mut();
        let mut descriptor: PSECURITY_DESCRIPTOR = null_mut();
        // SAFETY: the path ends in a zero, and both results outlive the call. `owner` points into
        // `descriptor`, which is freed after its last use.
        unsafe {
            let status = GetNamedSecurityInfoW(
                path.as_ptr(),
                SE_FILE_OBJECT,
                OWNER_SECURITY_INFORMATION,
                &mut owner,
                null_mut(),
                null_mut(),
                null_mut(),
                &mut descriptor,
            );
            let owned = status == 0
                && !owner.is_null()
                && (is_current_user(owner) || is_own_administrators(owner));
            LocalFree(descriptor);
            owned
        }
    }

    /// `owner` has to be a valid SID.
    unsafe fn is_current_user(owner: PSID) -> bool {
        let mut token: HANDLE = null_mut();
        // The user's SID is at most 68 bytes and follows the struct. Its pointer needs the alignment.
        let mut user = [0_u64; 16];
        let mut size = 0;
        // SAFETY: the buffer is aligned for TOKEN_USER and its size is given in bytes.
        unsafe {
            if OpenProcessToken(GetCurrentProcess(), TOKEN_QUERY, &mut token) == 0 {
                return false;
            }
            let room = size_of_val(&user) as u32;
            let read =
                GetTokenInformation(token, TokenUser, user.as_mut_ptr().cast(), room, &mut size);
            CloseHandle(token);
            read != 0 && EqualSid(owner, (*user.as_ptr().cast::<TOKEN_USER>()).User.Sid) != 0
        }
    }

    /// `owner` has to be a valid SID.
    unsafe fn is_own_administrators(owner: PSID) -> bool {
        let mut member = 0;
        // SAFETY: a null token asks about the thread, and the answer outlives the call.
        unsafe {
            IsWellKnownSid(owner, WinBuiltinAdministratorsSid) != 0
                && CheckTokenMembership(null_mut(), owner, &mut member) != 0
                && member != 0
        }
    }
}

#[cfg(test)]
#[allow(clippy::unwrap_used)]
mod tests {
    use super::*;

    #[test]
    fn a_folder_of_another_user_is_passed_over() {
        let home = tempfile::tempdir().unwrap();
        let theirs = home.path().join("ours/theirs");
        std::fs::create_dir_all(&theirs).unwrap();
        std::fs::write(theirs.join("rig.yaml"), "").unwrap();
        let machine = Machine::default();
        let search = Search {
            flag: None,
            environment: None,
            current_folder: Some(&theirs),
            machine: &machine,
            home: home.path(),
        };
        let find = || search.find_owned(|folder| folder != theirs);
        assert_eq!(find(), Err(FindRepoError::NotOwned { skipped: theirs.clone() }));
        let ours = home.path().join("ours");
        std::fs::write(ours.join("rig.yaml"), "").unwrap();
        let found = find().unwrap();
        assert_eq!((found.path, found.skipped), (ours, Some(theirs.clone())));
    }

    #[test]
    fn the_user_owns_what_they_make_and_not_the_folder_of_the_system() {
        let made = tempfile::tempdir().unwrap();
        assert!(owner::is_user(made.path()));
        #[cfg(unix)]
        if rustix::process::geteuid().is_root() {
            return;
        }
        let system = if cfg!(windows) { r"C:\Windows" } else { "/" };
        assert!(!owner::is_user(Path::new(system)));
    }
}
