//go:build windows

package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	innoInstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\{A50359EB-9D85-4AFA-9113-A36D12C825EC}_is1`
	rootBindingKey = `Software\Linkgate\Installer`
)

var (
	rootCustom       = flag.Bool("install-allow-custom-root", false, "向导内部非默认目录验收开关")
	rootPhase        = flag.String("install-root-phase", "", "向导内部安装目录核验阶段")
	rootTicket       = flag.String("install-root-ticket", "", "向导内部安装目录身份")
	archiveUninstall = flag.Bool("install-archive-uninstall", false, "由向导卸载并归档安装器元数据与快照")
	rootRegister     = flag.String("install-root-binding", "", "向导内部预留目录身份")
	dosDevice        = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|CONIN\$|CONOUT\$|COM[1-9¹²³]|LPT[1-9¹²³])$`)
)

const installerArchiveRetainedExitCode = 23

func init() {
	platformInstallExitCode = func(err error) int {
		var retained *installerArchiveRetainedError
		if errors.As(err, &retained) {
			return installerArchiveRetainedExitCode
		}
		return 1
	}
	validateInstallModifiers = func(install, uninstall bool) error {
		if *archiveUninstall && (!uninstall || install || windowsInstall.dryrun) {
			return fmt.Errorf("归档选项只适用于向导卸载")
		}
		if *rootPhase != "" {
			if !install || uninstall || !windowsInstall.preflight || *rootRegister != "" {
				return fmt.Errorf("无效的向导目录核验参数")
			}
		} else if ((*rootCustom || *rootTicket != "") && (!install || uninstall || !windowsInstall.preflight)) ||
			(*rootRegister != "" && (!install || uninstall || windowsInstall.dryrun || *rootTicket != "")) {
			return fmt.Errorf("无效的向导目录身份参数")
		}
		return nil
	}
}

func cleanInstallerRoot(path string) (string, error) {
	// Reject aliases before filepath.Clean or Win32 can silently reinterpret them.
	if len(path) < 4 || path[1:3] != `:\` || !(path[0] >= 'A' && path[0] <= 'Z' || path[0] >= 'a' && path[0] <= 'z') ||
		len(utf16.Encode([]rune(path))) > 160 {
		return "", fmt.Errorf("请选择本机固定盘上的专用子目录（最多 160 个 UTF-16 单元），不能选盘根、网络路径或相对路径")
	}
	for _, part := range strings.Split(path[3:], `\`) {
		base, _, _ := strings.Cut(part, ".")
		if part == "" || strings.TrimSpace(part) != part || strings.HasSuffix(part, ".") || strings.ContainsAny(part, `<>:"/|?*`) ||
			strings.IndexFunc(part, func(r rune) bool { return r < 32 }) >= 0 || dosDevice.MatchString(strings.TrimRight(base, " ")) {
			return "", fmt.Errorf("安装目录含空组件、设备名或无法安全核验的字符")
		}
	}
	return path, nil
}

type innoRoot struct{ path, uninstaller string }
type installerRegistration struct{ root, stamp, uninstaller string }

var innoUninstallerBase = regexp.MustCompile(`^unins[0-9]{3}$`)

// Inno's normal UninstallString is either a quoted executable path or an
// unquoted command with no whitespace. No arguments, expansion or aliases.
func parseRegisteredUninstaller(root, command string) (string, error) {
	path := command
	if len(path) >= 2 && path[0] == '"' && path[len(path)-1] == '"' {
		path = path[1 : len(path)-1]
	} else if strings.ContainsAny(path, " \t\r\n") {
		return "", fmt.Errorf("卸载登记必须只包含卸载程序路径")
	}
	name := strings.ToLower(filepath.Base(path))
	base := strings.TrimSuffix(name, ".exe")
	if !strings.HasSuffix(name, ".exe") || !innoUninstallerBase.MatchString(base) ||
		!strings.EqualFold(path, filepath.Join(root, name)) {
		return "", fmt.Errorf("卸载登记不是原目录下的 Inno 卸载程序")
	}
	return base, nil
}

func uninstallerCompanion(base, name string) bool {
	return base != "" && (name == base+".exe" || name == base+".dat" || name == base+".msg")
}

func looksLikeUninstallerFile(name string) bool {
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	return innoUninstallerBase.MatchString(base) && uninstallerCompanion(base, name)
}

func validateUninstallerFiles(root, base string, check func(string) error) error {
	if !innoUninstallerBase.MatchString(base) {
		return fmt.Errorf("卸载登记缺少有效的文件名")
	}
	for _, ext := range []string{".exe", ".dat", ".msg"} {
		if err := check(filepath.Join(root, base+ext)); err != nil && !(ext == ".msg" && errors.Is(err, os.ErrNotExist)) {
			return fmt.Errorf("登记卸载程序或配套文件不可核验：%w", err)
		}
	}
	return nil
}

func verifyRegisteredUninstaller(reg installerRegistration) error {
	return validateUninstallerFiles(reg.root, reg.uninstaller, func(path string) error {
		h, _, err := openInstallerPath(path, 0, false)
		if err == nil {
			windows.CloseHandle(h)
		}
		return err
	})
}

func optionalRegString(key registry.Key, name string) (string, error) {
	value, kind, err := key.GetStringValue(name)
	if err == nil && kind != registry.SZ {
		return "", fmt.Errorf("安装登记值不是普通字符串")
	}
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	return value, err
}

func readInnoRoot(hive registry.Key, view uint32) (innoRoot, error) {
	key, err := registry.OpenKey(hive, innoInstallKey, registry.QUERY_VALUE|view)
	if errors.Is(err, registry.ErrNotExist) {
		return innoRoot{}, nil
	}
	if err != nil {
		return innoRoot{}, err
	}
	defer key.Close()
	location, err := optionalRegString(key, "InstallLocation")
	if err != nil {
		return innoRoot{}, err
	}
	appPath, err := optionalRegString(key, "Inno Setup: App Path")
	if err != nil {
		return innoRoot{}, err
	}
	location, appPath = strings.TrimSuffix(location, `\`), strings.TrimSuffix(appPath, `\`)
	if location == "" {
		location = appPath
	}
	uninstaller, err := optionalRegString(key, "UninstallString")
	if err != nil {
		return innoRoot{}, err
	}
	base, parseErr := parseRegisteredUninstaller(location, uninstaller)
	if !filepath.IsAbs(location) || filepath.Clean(location) != location || appPath != "" && !sameWindowsPath(location, appPath) || parseErr != nil {
		return innoRoot{}, fmt.Errorf("Inno 卸载登记不完整或冲突，请从原安装修复；不会改用默认盘")
	}
	return innoRoot{path: location, uninstaller: base}, nil
}

func reconcileInstallerRegistry(user []innoRoot, machine bool, binding string) (installerRegistration, error) {
	var result installerRegistration
	if machine {
		return result, fmt.Errorf("存在计算机级 Linkgate 登记，当前用户向导不会接管")
	}
	for _, entry := range user {
		if entry.path == "" {
			continue
		}
		if result.root != "" && (!sameWindowsPath(result.root, entry.path) || result.uninstaller != entry.uninstaller) {
			return result, fmt.Errorf("两个注册表视图的 Linkgate 安装位置冲突")
		}
		result.root, result.uninstaller = entry.path, entry.uninstaller
	}
	if binding != "" {
		root, stamp, ok := strings.Cut(binding, "|")
		if !ok || stamp == "" || !sameWindowsPath(root, result.root) {
			return result, fmt.Errorf("非默认目录绑定与卸载登记缺失或冲突，请先恢复原安装；不会退回默认盘")
		}
		result.stamp = stamp
	}
	return result, nil
}

func readInstallerRegistration() (installerRegistration, error) {
	var entries []innoRoot
	var machine bool
	for _, view := range []uint32{registry.WOW64_64KEY, registry.WOW64_32KEY} {
		entry, err := readInnoRoot(registry.CURRENT_USER, view)
		if err != nil {
			return installerRegistration{}, err
		}
		entries = append(entries, entry)
		key, err := registry.OpenKey(registry.LOCAL_MACHINE, innoInstallKey, registry.QUERY_VALUE|view)
		if err == nil {
			machine = true
			key.Close()
		} else if !errors.Is(err, registry.ErrNotExist) {
			return installerRegistration{}, err
		}
	}
	binding, err := readCustomRootBinding()
	if err != nil {
		return installerRegistration{}, err
	}
	return reconcileInstallerRegistry(entries, machine, binding)
}

func readCustomRootBinding() (string, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, rootBindingKey, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer key.Close()
	binding, kind, err := key.GetStringValue("RootBinding")
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err == nil && (kind != registry.SZ || binding == "") {
		err = fmt.Errorf("非默认目录绑定损坏，拒绝接管")
	}
	return binding, err
}

func (r installerRegistration) checkTarget(path, defaultDir string, customAllowed bool) error {
	if r.root != "" && !sameWindowsPath(r.root, path) {
		return fmt.Errorf("只允许在已登记的 Linkgate 原目录原位安装：%s；不会改用其他盘", r.root)
	}
	if sameWindowsPath(path, defaultDir) {
		if r.stamp != "" {
			return fmt.Errorf("默认安装路径与非默认目录绑定冲突")
		}
		return nil
	}
	if !customAllowed {
		return fmt.Errorf("此构建仅支持默认 Linkgate 安装目录；非默认目录需要显式验收构建且只能手工原位升级")
	}
	if r.root != "" && r.stamp == "" {
		return fmt.Errorf("已登记的非默认目录缺少卷与目录身份，拒绝接管")
	}
	return nil
}

func rootsOverlap(a, b string) bool {
	a = strings.ToLower(filepath.Clean(a))
	b = strings.ToLower(filepath.Clean(b))
	return a == b || strings.HasPrefix(a, b+`\`) || strings.HasPrefix(b, a+`\`)
}

func installerDefaultRoot() (string, error) {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return "", fmt.Errorf("无法确定当前用户的默认安装目录")
	}
	return filepath.Join(base, "Linkgate"), nil
}

// A handle without FILE_SHARE_DELETE prevents a checked component from being
// renamed while its descendants are inspected or the private directory is made.
func openInstallerPath(path string, access uint32, directory bool) (windows.Handle, windows.ByHandleFileInformation, error) {
	var info windows.ByHandleFileInformation
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return windows.InvalidHandle, info, err
	}
	h, err := windows.CreateFile(name, access|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return h, info, err
	}
	err = windows.GetFileInformationByHandle(h, &info)
	if err == nil && (info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		(info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory || !directory && info.NumberOfLinks != 1) {
		err = fmt.Errorf("拒绝重解析点、硬链接或错误文件类型：%s", filepath.Base(path))
	}
	if err != nil {
		windows.CloseHandle(h)
		return windows.InvalidHandle, info, err
	}
	return h, info, nil
}

var getInstallerAce = windows.NewLazySystemDLL("advapi32.dll").NewProc("GetAce")

type installerACE struct {
	typ, flags     uint8
	size           uint16
	mask, sidStart uint32
}

func trustedInstallerSID(sid, user *windows.SID) bool {
	return sid.Equals(user) || sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) ||
		// Windows Resource Protection can own system-volume ancestors.
		sid.String() == "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
}

type installerACLKind uint8

const (
	installerVolumeRoot installerACLKind = iota
	installerAncestor
	installerLeaf
)

const installerDeleteChild = 0x40

func installerForeignRights(aceMask uint32, inheritOnly bool, kind installerACLKind) bool {
	if inheritOnly && kind != installerLeaf {
		return false
	}
	// A volume root itself cannot be renamed/replaced by FILE_DELETE or ordinary
	// Modify. DELETE_CHILD can delete its immediate children regardless of their
	// ACL; DAC/owner changes can grant that access. Descendants get separate checks.
	mask := uint32(installerDeleteChild | windows.WRITE_DAC | windows.WRITE_OWNER | windows.GENERIC_ALL | windows.MAXIMUM_ALLOWED)
	if kind != installerVolumeRoot {
		mask |= windows.DELETE | windows.FILE_WRITE_ATTRIBUTES | windows.FILE_WRITE_EA | windows.GENERIC_WRITE
	}
	if kind == installerLeaf {
		mask |= windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA
	}
	return aceMask&mask != 0
}

func checkInstallerACL(h windows.Handle, user *windows.SID, kind installerACLKind) error {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !trustedInstallerSID(owner, user) {
		return fmt.Errorf("安装路径由其他用户掌控")
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return fmt.Errorf("安装目录权限无法安全核验")
	}
	// ACL header: revision (1), reserved (1), size (2), ACE count (2), reserved (2).
	count := (*[4]uint16)(unsafe.Pointer(acl))[2]
	for i := uint16(0); i < count; i++ {
		var ace *installerACE
		ok, _, err := getInstallerAce.Call(uintptr(unsafe.Pointer(acl)), uintptr(i), uintptr(unsafe.Pointer(&ace)))
		if ok == 0 || ace == nil {
			return fmt.Errorf("无法读取安装目录权限条目：%w", err)
		}
		if kind != installerLeaf && ace.flags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		switch ace.typ {
		case 1: // ACCESS_DENIED_ACE_TYPE; the live access check already honored denies.
		case 0: // ACCESS_ALLOWED_ACE_TYPE
			sid := (*windows.SID)(unsafe.Pointer(&ace.sidStart))
			if installerForeignRights(ace.mask, ace.flags&windows.INHERIT_ONLY_ACE != 0, kind) && !trustedInstallerSID(sid, user) {
				return fmt.Errorf("安装路径可被其他用户写入或替换；请选私有父目录下的新目录")
			}
		default:
			return fmt.Errorf("安装目录包含无法核验的权限规则")
		}
	}
	return nil
}

func physicalStamp(volume string, info windows.ByHandleFileInformation) string {
	// Kept in sync with BindingStamp in linkgate.iss (uninstall checks this
	// before executing anything under {app}). NTFS index plus creation time.
	return fmt.Sprintf("%s;%08X;%08X;%08X;%08X;%08X", volume, info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow,
		info.CreationTime.HighDateTime, info.CreationTime.LowDateTime)
}

type checkedRoot struct {
	path, volume, stamp string
	missing             bool
	user                *windows.SID
	handles             []windows.Handle
}

func (r *checkedRoot) close() {
	for _, h := range r.handles {
		windows.CloseHandle(h)
	}
}

func inspectCustomRoot(path string) (*checkedRoot, error) {
	drive, _ := windows.UTF16PtrFromString(path[:3])
	if windows.GetDriveType(drive) != windows.DRIVE_FIXED {
		return nil, fmt.Errorf("安装盘缺失或不是本机固定盘；不会使用其他盘")
	}
	var guid, fs [128]uint16
	if err := windows.GetVolumeNameForVolumeMountPoint(drive, &guid[0], uint32(len(guid))); err != nil {
		return nil, fmt.Errorf("无法核验本机卷身份：%w", err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	r := &checkedRoot{path: path, volume: windows.UTF16ToString(guid[:]), user: user.User.Sid}
	ok := false
	defer func() {
		if !ok {
			r.close()
		}
	}()
	// Walk from the volume outwards, never following any reparse point.
	prefix := path[:3]
	parts := append([]string{""}, strings.Split(path[3:], `\`)...)
	for i, part := range parts {
		if i != 0 {
			prefix = filepath.Join(prefix, part)
		}
		last := i == len(parts)-1
		access := uint32(windows.READ_CONTROL | windows.FILE_LIST_DIRECTORY)
		if last {
			access |= windows.FILE_LIST_DIRECTORY | windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | installerDeleteChild
		}
		h, info, err := openInstallerPath(prefix, access, true)
		if last && (errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND)) {
			// Probe permission without creating a file or changing an ACL.
			parent, _, parentErr := openInstallerPath(filepath.Dir(path), windows.FILE_APPEND_DATA, true)
			if parentErr != nil {
				return nil, fmt.Errorf("当前用户不能在选定父目录创建专用目录：%w", parentErr)
			}
			windows.CloseHandle(parent)
			r.missing = true
			break
		}
		if err != nil {
			return nil, fmt.Errorf("安装盘、父目录或当前用户写权限不可用：%w", err)
		}
		r.handles = append(r.handles, h)
		kind := installerAncestor
		if i == 0 {
			kind = installerVolumeRoot
		} else if last {
			kind = installerLeaf
		}
		if err := checkInstallerACL(h, r.user, kind); err != nil {
			return nil, err
		}
		if i == 0 {
			if err := windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, nil, &fs[0], uint32(len(fs))); err != nil || windows.UTF16ToString(fs[:]) != "NTFS" {
				return nil, fmt.Errorf("非默认安装仅支持可核验权限的本机固定 NTFS 卷")
			}
		}
		var final [512]uint16
		n, err := windows.GetFinalPathNameByHandle(h, &final[0], uint32(len(final)), 0)
		if err != nil || n >= uint32(len(final)) || !sameWindowsPath(windows.UTF16ToString(final[:]), `\\?\`+prefix) {
			return nil, fmt.Errorf("拒绝替代盘符或非规范目录别名")
		}
		r.stamp = physicalStamp(r.volume, info)
	}
	ok = true
	return r, nil
}

func (r *checkedRoot) ticket() string {
	if r.missing {
		return "missing;" + r.stamp
	}
	return r.stamp
}

func (r *checkedRoot) makePrivate() error {
	sid := r.user.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(r.path)
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	// An existing directory (including one just inserted by someone else)
	// is never adopted here. The protected ACL is set at creation, not after.
	return windows.CreateDirectory(name, &sa)
}

var customInstallerEntries = map[string]bool{
	"linkgate.exe": false, "linkgate-tray.exe": false, "install-state.json": false,
	"common.ps1": false, "transaction.ps1": false, "setup-helper.ps1": false, "update-functions.ps1": false,
	"backups": true,
}

func validateRootStamp(actual, registered, expected, phase string, missing bool) error {
	if registered != "" && (missing || !strings.EqualFold(actual, registered)) ||
		phase != "inspect" && (expected == "" || !strings.EqualFold(actual, expected)) {
		return fmt.Errorf("安装卷或目录身份已变化，拒绝写入；请恢复原盘与原目录，不会使用默认盘")
	}
	return nil
}

func (r *checkedRoot) checkContents(allowOwned bool, uninstaller string, registered, uninstall bool) error {
	if r.missing {
		if allowOwned {
			return fmt.Errorf("已选安装目录已消失或卷已变化")
		}
		return nil
	}
	entries, err := os.ReadDir(r.path)
	if err != nil {
		return err
	}
	present := map[string]bool{}
	for _, e := range entries {
		name := strings.ToLower(e.Name())
		if uninstall && (name == installerArchiveName || name == "backups") {
			continue
		}
		if name == installerArchiveName {
			if err := r.verifyArchiveBucket(); err != nil {
				return err
			}
			continue // Only this same-user, same-root archive may remain on reinstall.
		}
		if !allowOwned {
			return fmt.Errorf("首次选择的安装目录必须为空或只含本安装器的归档；不会接管现有文件或便携版")
		}
		directory, known := customInstallerEntries[name]
		known = known || uninstallerCompanion(uninstaller, name)
		if !known && uninstall {
			continue // Inno removes its own named entries only; leave unrelated user files in place.
		}
		if !known || present[name] {
			return fmt.Errorf("已选目录有未登记文件或重复名称，拒绝覆盖")
		}
		h, _, err := openInstallerPath(filepath.Join(r.path, e.Name()), windows.READ_CONTROL, directory)
		if err != nil {
			return err
		}
		err = checkInstallerACL(h, r.user, installerLeaf)
		windows.CloseHandle(h)
		if err != nil {
			return err
		}
		present[name] = true
	}
	if registered && (!present["install-state.json"] || !present[uninstaller+".exe"] || !present[uninstaller+".dat"]) {
		return fmt.Errorf("已登记安装缺少状态或卸载文件，请恢复原安装而不是覆盖")
	}
	return nil
}

func checkDefaultRootConflict(dir string) error {
	if attrs, err := windows.GetFileAttributes(windows.StringToUTF16Ptr(dir)); err == nil {
		if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
			return fmt.Errorf("默认安装目录存在外来状态，未接管")
		}
	} else if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) && !errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return err
	}
	// Tray/runtime diagnostics intentionally remain in LOCALAPPDATA. Do not
	// mistake logs for another install, but refuse inactive legacy/portable files.
	for _, name := range []string{"linkgate.exe", "linkgate-tray.exe", "install-state.json", "setup-helper.ps1"} {
		_, err := os.Lstat(filepath.Join(dir, name))
		if err == nil || !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("默认目录仍有另一套 Linkgate 安装或无法核验其状态；不会迁移或覆盖")
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		if looksLikeUninstallerFile(strings.ToLower(entry.Name())) {
			return fmt.Errorf("默认目录仍有另一套 Linkgate 卸载文件，不会跨盘接管")
		}
	}
	return nil
}

func installerRootPhase(path, phase, expected string, customAllowed bool) (string, error) {
	defaultDir, err := installerDefaultRoot()
	if err != nil {
		return "", err
	}
	reg, err := readInstallerRegistration()
	if err != nil {
		return "", err
	}
	if phase == "discover" {
		if reg.root == "" {
			return "fresh|" + defaultDir, nil
		}
		if err := reg.checkTarget(reg.root, defaultDir, customAllowed); err != nil {
			return "", err
		}
		return "registered|" + reg.root, nil
	}
	if err := reg.checkTarget(path, defaultDir, customAllowed); err != nil {
		return "", err
	}
	custom := !sameWindowsPath(path, defaultDir)
	if !custom {
		if phase == "uninstaller" && expected == "default" {
			if reg.root == "" {
				return "unins000", nil
			}
			if err := verifyRegisteredUninstaller(reg); err != nil {
				return "", err
			}
			return reg.uninstaller, nil
		}
		if phase == "inspect" || (phase == "reserve" || phase == "guard") && expected == "default" {
			return "default", nil
		}
		return "", fmt.Errorf("默认安装预检身份不一致")
	}
	if _, err := cleanInstallerRoot(path); err != nil {
		return "", err
	}
	if phase == "uninstaller" && reg.root == "" {
		// The same reserved-empty check prevents accidentally picking an existing pair.
		if _, err := installerRootPhase(path, "reserved", expected, customAllowed); err != nil {
			return "", err
		}
		return "unins000", nil
	}
	profile, err := os.UserHomeDir()
	if err != nil || rootsOverlap(path, filepath.Join(profile, ".linkgate")) || rootsOverlap(path, defaultDir) {
		return "", fmt.Errorf("程序目录不能与默认安装路径或用户数据目录重叠")
	}
	if windows.GetCurrentProcessToken().IsElevated() {
		return "", fmt.Errorf("选盘安装只支持当前用户的非提权会话")
	}
	if err := checkDefaultRootConflict(defaultDir); err != nil {
		return "", err
	}
	r, err := inspectCustomRoot(path)
	if err != nil {
		return "", err
	}
	defer r.close()
	if err := validateRootStamp(r.ticket(), reg.stamp, expected, phase, r.missing); err != nil {
		return "", err
	}
	switch phase {
	case "inspect", "reserve", "reserved":
		if err := r.checkContents(reg.root != "", reg.uninstaller, reg.root != "", false); err != nil {
			return "", err
		}
		if phase == "reserve" && r.missing {
			if err := r.makePrivate(); err != nil {
				return "", fmt.Errorf("未能独占创建专用空目录：%w", err)
			}
			fresh, err := inspectCustomRoot(path)
			if err != nil {
				return "", err
			}
			defer fresh.close()
			if fresh.missing || !strings.EqualFold(fresh.volume, r.volume) {
				return "", fmt.Errorf("创建后无法核验目录或卷已变化")
			}
			if err := fresh.checkContents(false, "", false, false); err != nil {
				return "", err
			}
			return fresh.ticket(), nil
		}
	case "guard", "uninstall", "uninstaller":
		uninstaller := reg.uninstaller
		if reg.root == "" && phase == "guard" {
			// Before Inno writes its record, rollback may see the fresh pair.
			uninstaller = "unins000"
		}
		if err := r.checkContents(true, uninstaller, reg.root != "", phase == "uninstall"); err != nil {
			return "", err
		}
		if phase == "uninstaller" {
			return reg.uninstaller, nil
		}

	default:
		return "", fmt.Errorf("未知的安装目录核验阶段")
	}
	return r.ticket(), nil
}

func guardDirectWindowsInstall(dir string, preflight, uninstall bool) (bool, error) {
	defaultDir, err := installerDefaultRoot()
	if err != nil {
		return false, err
	}
	if uninstall && sameWindowsPath(dir, defaultDir) {
		// Legacy default uninstall checks its shortcut/task/process ownership. It
		// does not need the installer archive, ACL/volume or the Inno data pair.
		binding, err := readCustomRootBinding()
		if err == nil && binding != "" {
			err = fmt.Errorf("另有已绑定的非默认 Linkgate 安装，拒绝清理默认目录的启动项")
		}
		return false, err
	}
	reg, err := readInstallerRegistration()
	if err != nil {
		return false, err
	}
	if reg.root != "" && !sameWindowsPath(reg.root, dir) {
		return false, fmt.Errorf("Linkgate 已登记在其他安装目录，拒绝修改启动项或安装状态")
	}
	if sameWindowsPath(dir, defaultDir) {
		return false, nil
	}
	expected, phase := reg.stamp, "guard"
	if *rootRegister != "" {
		expected = *rootRegister
		if preflight {
			phase = "reserved"
		}
	}
	if preflight && *rootTicket != "" {
		expected, phase = *rootTicket, "inspect"
	}
	if expected == "" && reg.root == "" && !preflight {
		return false, nil // Preserve existing ZIP/legacy CLI installations.
	}
	if expected == "" || preflight && *rootRegister == "" && !*rootCustom {
		return false, fmt.Errorf("非默认目录缺少向导预检身份")
	}
	if uninstall {
		phase = "uninstall"
	}
	observed, err := installerRootPhase(dir, phase, expected, true)
	if err == nil && !strings.EqualFold(observed, expected) {
		err = fmt.Errorf("从预检开始安装卷或目录身份已变化，未做修改")
	}
	return true, err
}
