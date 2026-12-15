# abstraction.cas contract

Binds: `cas.thrift`

`cas.thrift` names `abstraction.cas/store@1`, a direct language interface
with no endpoint. This page holds the rules for where the CAS lock lives:
which spellings of one file share it, and how far it reaches. The other rules
implementations sharing a file agree on are in the README's
[What a fourth implementation must do](README.md#what-a-fourth-implementation-must-do).

## Reading this page

The key words "MUST", "MUST NOT", "SHOULD" and "MAY" in this page are to be
interpreted as described in RFC 2119 and RFC 8174, when, and only when, they
appear in all capitals, as shown here.

## Ownership and compatibility

TD3's 0.8 target is one Go writer inside services/providers. Generated language
clients call the service owning shared state; a shared C++ client transport does
not require a C++ CAS implementation. CAS remains an internal direct primitive,
not a new public service. The source architecture's small-state ownership row
links the current TD3 disposition and its service-first authority.

The standalone C++ compatibility source retains its existing API and package;
it is omitted from the aggregate root SDK. The unpublished ABI1/control surface
is withdrawn. A-LANDED records this completed selective source retirement
(`backlog/history/A-LANDED.md`). Python's payload remains in its pinned adopter
archives. Old Python/C++ v0.1.0 tags
remain immutable. These retained sources do not change the Go-writer target or
introduce a Go native-runtime dependency. The shared-file rules below continue
to govern retained compatibility implementations.

## Divergences

- **`Read(path)`.** The path is an explicit local-binding extension: it names
  a file on the provider's machine and is meaningful only there. CAS is a
  direct provider utility with no IPC endpoint. Applications use the service
  owning their state; a serialized path supplies no filesystem authority.

## Lock

**[CAS-L1] Every spelling of one file takes one lock.** Writers that name
one data file through different spellings MUST exclude each other. The lock
is keyed on the parent folder plus the leaf, never on the data file's own
identity, which every write replaces by renaming a new file over it. An
implementation passes the original spelling to the file identity owner and
names the data file, its lock and its staging directory from the leaf and
folder paths that owner gives it (`fileid.ResolveLeaf`, ID-F7). The owner
walks `..` physically on POSIX and preserves verbatim Windows names. Its
answer names the folder at its final path after
junctions, symbolic links and 8.3 aliases, and the leaf as the folder holds
it, an 8.3 alias in its long form. The beside lock is that spelling plus
`.lock`. A placement locates the file below its root by file identity, so
every spelling below root names one `<side>/<rel>.lock` and one target
`<root>/<rel>`. The file's own name is read as written apart from an 8.3
alias: a symbolic or hard link at that name is replaced by the rename, and
its target keeps its value. An 8.3-shaped name of a file that does not exist
yet stays as written.

Before this rule the lock was the given spelling plus `.lock`. Writers through
`counter-record.json` and its alias `COUNTE~1.JSO` kept 160 of 320 updates on
Windows, and writers through `root/counter-record` and
`root/link/../counter-record`, where the kernel reads `link/..` from the
link's target, kept 171 of 320 on Linux. `TestTwoSpellingsOfOneFileLoseNoUpdate`
in `go/spelling_test.go` runs both, an 8.3 alias of the folder, a junction on
Windows, a symbolic link to the folder on Linux and macOS, and a plain `..`,
beside the file and through a placement.

**[CAS-L2] The lock holds within one host.** A byte-range lock and a `flock`
exclude only writers on the host that holds the volume. Writers on a PC over
SMB and writers on the NAS's own volume each took the lock while the other
held it and lost or refused 147 to 149 of 2150 updates in three runs; six
writers on one host lost none of 1800 (2026-09-08, the README's "The lock is
one machine's"). [`Write`](https://openabstractions.github.io/reference.html#concept-cas.write-file), [`Change`](https://openabstractions.github.io/reference.html#concept-cas.change) and `Sweep`, and a placement's root and
side, MUST refuse a path that `identity.LocalPath` refuses, before opening
anything there, with the reason it gives. On Windows it reads the spelling
and the type of the drive the spelling names: a UNC path, a `\\.\` path and
a network drive are refused. A folder link on a local drive whose target is
a share passes that check, and writers through it lock across hosts. On
Linux a network file system and a FUSE mount of unknown type are refused, on
macOS a volume without `MNT_LOCAL`, and on both a volume that does not
report its type within identity's deadline of 500 ms; such a write is
refused where it used to wait.
Identity's deadline is now the caller's own (identity ID-F3); a volume that
does not report in that time is not known yet, and the write answers
`unavailable`, reason `volume:not_answering`, to be tried again.
In WSL a Windows drive under `/mnt` is a 9P
file system and is refused: its Windows writers lock through another kernel.
In Go `cas.LocalPath` gives the same answer for a store's root, and the error
matches `errors.Is(err, identity.ErrNotLocalPath)`. [`Read`](https://openabstractions.github.io/reference.html#concept-cas.read-file) takes no lock and
reads any path. Writers on two hosts change one record through the owning
service's API with a revision precondition, as config's base and revision
and rights' expected revision do. `TestAFileOnANetworkShareIsRefused` in
`go/share_test.go` refuses `\\localhost\C$` on Windows and a volume
identity treats as a network one on Linux and macOS, and leaves the folder
empty.

Two kinds of store meet this refusal. A `job` file store refuses its root
when it opens (`job.NewFileStore`), and the `nas` download delegate refuses
a store on a share. The runtime obtains `nas_store` and the run overrides
`ABSTRACTION_NAS_STORE` or `--jobs-download-nas-root` through the settings
service and prepares the NAS provider in its executor lifetime. Until
that read and preparation succeed, new NAS admission is unavailable;
an unavailable or refused setting creates no provider pin or delegated
write. Accepted NAS work retains its binding and waits while independent
runtime services keep serving. The one-host refusal precedes any new
provider pin or delegated write. The PC and the NAS both wrote
that store's records, which is the two-host case measured above. A `jobd` on
the NAS keeps its store on its own volume. State kept under the roaming
profile (`os.UserConfigDir`: config's user file, asks, rights, download's
refusals, the Panel's setup records and the gateway's handles) is refused
when Windows redirects `AppData\Roaming` to a share or a network drive.

**[CAS-L3] A held folder names the same lock.** `ReadLimitAt(ctx,
parent, name, maxBytes)` and `ChangeLimitAt(ctx, parent, name, maxBytes,
edit)` are `ReadLimitContext` and `ChangeLimitContext` of `name` in the folder
the `fileid.Handle` `parent` holds. The lock is `name + ".lock"` in that
folder, the file a pathname writer of the folder and leaf locks under CAS-L1,
so pathname writers and held writers exclude each other. `name` passes
`fileid.SafeName` and is the leaf as the folder holds it; an existing file the
folder holds under another name answers an error matching
`fileid.ErrUnsafeName`. A zero handle answers `fileid.ErrNoFile`. Every name
opens relative to the held handle and follows no link: the lock, the record,
the staged file (`fileid.CreateExclusive`), the rename and the cleanup. A
symbolic link, a name-surrogate reparse point or a file with more than one
name at the lock or the record answers an error matching `fileid.ErrLink`,
and nothing at that name changes. Compare, edit, size bound, staging, flush
and replace order are `ChangeLimitContext`'s, the directory flush uses the
held handle, the caller's deadline bounds the lock wait, and
`WithCommitCheck` applies unchanged.

A held call refuses a folder or file whose volume, read through its open
descriptor or handle with `fileid.LocalHandle`, is not local, with CAS-L2's
reason. It checks the held folder at admission and each lock and record it
opens, before any effect on it. On Linux and macOS the held folder passes
`privatedir.CheckHeldParent`.

On POSIX a held write or removal opens nothing through a link, follows no
link and changes no link's target. Immediately before its final `renameat`
or `unlinkat` it compares the entry, read with `AT_SYMLINK_NOFOLLOW` relative
to the held folder, with the file it compared, and returns `ErrMoved` on a
difference. The interval between that comparison and the final call is open
only to the same account. On Windows removal acts on the compared handle and
replacement renames the staged handle into the held folder. An absent record
is created with `renameat2(RENAME_NOREPLACE)` on Linux and
`renameatx_np(RENAME_EXCL)` on macOS, and Linux replaces a present record with
`RENAME_EXCHANGE`, exchanging back with `ErrMoved` when the displaced entry is
not the compared one; a file system that refuses a flag gets the comparison
and a plain rename, with one log line.

On POSIX a held call refuses an existing lock or record whose owner is
neither this process's effective user nor root, with an error matching
`errors.ErrUnsupported`. In a held folder that group or others may write, an
absent record is created with an exclusive rename. A lock is created with
`O_CREAT|O_EXCL|O_NOFOLLOW` before an existing one is opened.

On Windows a held call replaces an existing record only in a folder whose
owner and DACL let no account other than the caller's, SYSTEM or
Administrators add, remove, rename or rewrite its entries, and refuses an
existing lock or record owned outside them, with an error matching
`errors.ErrUnsupported`. In any other held folder it creates an absent record
without replacing and removes through the opened record. The check is
`privatedir.CheckOwnNamespace`, applied to the held folder and to every
existing lock and record.

`TestHeldAndPathWritersShareOneLock` (`go/held_test.go`) runs a pathname
writer and a held writer of one leaf without losing an update.
`TestHeldChangeLooksAtTheEntryLast` and `TestHeldRefusesForeignLeaves`
(`go/held_unix_test.go`) cover the last look, the exclusive create, the
exchange back, the unshared-parent rule and foreign leaves on Linux and
macOS. `TestHeldWindowsReplaceNeedsOwnNamespace` (`go/held_windows_test.go`)
covers the namespace rule and a reparse point at the lock.

**A lock attempt that waits for nothing.** The Go library's `TryLock(path,
shared)` takes the lock `LockContext` takes for path when nobody holds it and
returns at once otherwise: `acquired` false with no error means another
holder has it. `TestTryLockWaitsForNothing` (`go/trylock_test.go`) covers it.

## Conformance

Go meets CAS-L1, CAS-L2 and CAS-L3. The Python and C++ writers name the lock from
the spelling they are given and open a path on a share. Whether they keep a
writer is an open decision.
