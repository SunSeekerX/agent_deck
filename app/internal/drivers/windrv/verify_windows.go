//go:build windows

package windrv

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	wintrustDLL                        = windows.NewLazySystemDLL("wintrust.dll")
	crypt32DLL                         = windows.NewLazySystemDLL("crypt32.dll")
	procWinVerifyTrust                 = wintrustDLL.NewProc("WinVerifyTrust")
	procWTHelperProvDataFromSD         = wintrustDLL.NewProc("WTHelperProvDataFromStateData")
	procWTHelperGetProvSigner          = wintrustDLL.NewProc("WTHelperGetProvSignerFromChain")
	procCryptCATAdminAcquireContext2   = wintrustDLL.NewProc("CryptCATAdminAcquireContext2")
	procCryptCATAdminReleaseContext    = wintrustDLL.NewProc("CryptCATAdminReleaseContext")
	procCryptCATAdminCalcHashFromFile2 = wintrustDLL.NewProc("CryptCATAdminCalcHashFromFileHandle2")
	procCryptCATOpen                   = wintrustDLL.NewProc("CryptCATOpen")
	procCryptCATClose                  = wintrustDLL.NewProc("CryptCATClose")
	procCryptCATEnumerateMember        = wintrustDLL.NewProc("CryptCATEnumerateMember")
	procCertGetNameStringW             = crypt32DLL.NewProc("CertGetNameStringW")
)

var (
	// WINTRUST_ACTION_GENERIC_VERIFY_V2 {00AAC56B-CD44-11d0-8CC2-00C04FC295EE}
	winTrustActionGenericVerifyV2 = windows.GUID{
		Data1: 0x00AAC56B,
		Data2: 0xCD44,
		Data3: 0x11D0,
		Data4: [8]byte{0x8C, 0xC2, 0x00, 0xC0, 0x4F, 0xC2, 0x95, 0xEE},
	}
	// DRIVER_ACTION_VERIFY {F750E6C3-38EE-11d1-85E5-00C04FC295EE}
	driverActionVerifyGUID = windows.GUID{
		Data1: 0xF750E6C3,
		Data2: 0x38EE,
		Data3: 0x11D1,
		Data4: [8]byte{0x85, 0xE5, 0x00, 0xC0, 0x4F, 0xC2, 0x95, 0xEE},
	}
)

const (
	wtdUINone                 = 2
	wtdRevokeWholeChain       = 1
	wtdChoiceFile             = 1
	wtdChoiceCatalog          = 2
	wtdStateActionVerify      = 1
	wtdStateActionClose       = 2
	wtdRevocationExcludeRoot  = 0x00000080
	wtdCacheOnlyURLRetrieval  = 0x00001000
	wtdUIContextInstall       = 1
	certNameSimpleDisplayType = 4
)

type winTrustFileInfo struct {
	cbStruct      uint32
	pcwszFilePath *uint16
	hFile         windows.Handle
	pgKnownSubj   *windows.GUID
}

type winTrustCatalogInfo struct {
	cbStruct             uint32
	dwCatalogVersion     uint32
	pcwszCatalogFilePath *uint16
	pcwszMemberTag       *uint16
	pcwszMemberFilePath  *uint16
	hMemberFile          windows.Handle
	pbCalculatedFileHash *byte
	cbCalculatedFileHash uint32
	pcCatalogContext     uintptr
	hCatAdmin            windows.Handle
}

type winTrustData struct {
	cbStruct            uint32
	pPolicyCallbackData uintptr
	pSIPClientData      uintptr
	dwUIChoice          uint32
	fdwRevocationChecks uint32
	dwUnionChoice       uint32
	pUnion              unsafe.Pointer
	dwStateAction       uint32
	hWVTStateData       windows.Handle
	pwszURLReference    *uint16
	dwProvFlags         uint32
	dwUIContext         uint32
	pSignatureSettings  uintptr
}

type cryptProviderSgnr struct {
	cbStruct       uint32
	sftVerifyAsOf  windows.Filetime
	csCertChain    uint32
	pasCertChain   *cryptProviderCert
	dwSignerType   uint32
	psSigner       uintptr
	dwError        uint32
	csCounterSgnr  uint32
	pasCounterSgnr uintptr
	pChainContext  uintptr
}

type cryptProviderCert struct {
	cbStruct uint32
	pCert    *windows.CertContext
}

type cryptBlob struct {
	cbData uint32
	pbData *byte
}

type cryptAttrTypeValue struct {
	pszObjID *byte
	value    cryptBlob
}

type cryptAlgID struct {
	pszObjID   *byte
	parameters cryptBlob
}

type sipIndirectData struct {
	data            cryptAttrTypeValue
	digestAlgorithm cryptAlgID
	digest          cryptBlob
}

type cryptCatMember struct {
	cbStruct             uint32
	pwszReferenceTag     *uint16
	pwszFileName         *uint16
	gSubjectType         windows.GUID
	fdwMemberFlags       uint32
	pIndirectData        *sipIndirectData
	dwCertVersion        uint32
	dwReserved           uint32
	hReserved            windows.Handle
	sEncodedIndirectData cryptBlob
	sEncodedMemberInfo   cryptBlob
}

// VerifyFileSignatureStrict 安装前严格校验 .cat/.sys/.exe 文件的 Authenticode / WHQL 签名（含吊销链检查，Fail-Closed）。
func VerifyFileSignatureStrict(filePath string) (signer string, valid bool, err error) {
	return verifyFileSignature(filePath, true)
}

// VerifyFileSignatureCached 列表展示用本地缓存签名校验（不发起在线 CRL/OCSP 网络请求，零 UI 阻塞）。
func VerifyFileSignatureCached(filePath string) (signer string, valid bool, err error) {
	return verifyFileSignature(filePath, false)
}

func verifyFileSignature(filePath string, strictRevocation bool) (string, bool, error) {
	u16, err := windows.UTF16PtrFromString(filePath)
	if err != nil {
		return "", false, err
	}
	fi := winTrustFileInfo{
		cbStruct:      uint32(unsafe.Sizeof(winTrustFileInfo{})),
		pcwszFilePath: u16,
	}
	provFlags := uint32(wtdCacheOnlyURLRetrieval)
	revChecks := uint32(0)
	if strictRevocation {
		provFlags = wtdRevocationExcludeRoot
		revChecks = wtdRevokeWholeChain
	}
	data := winTrustData{
		cbStruct:            uint32(unsafe.Sizeof(winTrustData{})),
		dwUIChoice:          wtdUINone,
		fdwRevocationChecks: revChecks,
		dwUnionChoice:       wtdChoiceFile,
		pUnion:              unsafe.Pointer(&fi),
		dwStateAction:       wtdStateActionVerify,
		dwProvFlags:         provFlags,
		dwUIContext:         wtdUIContextInstall,
	}
	status, _, _ := procWinVerifyTrust.Call(
		0,
		uintptr(unsafe.Pointer(&winTrustActionGenericVerifyV2)),
		uintptr(unsafe.Pointer(&data)),
	)
	signerName := extractSignerDisplayName(data.hWVTStateData)

	// 无论成败必须 CLOSE 释放 WVTStateData 防止句柄泄漏
	data.dwStateAction = wtdStateActionClose
	_, _, _ = procWinVerifyTrust.Call(
		0,
		uintptr(unsafe.Pointer(&winTrustActionGenericVerifyV2)),
		uintptr(unsafe.Pointer(&data)),
	)

	if status != 0 {
		return signerName, false, fmt.Errorf("WinVerifyTrust failed: 0x%08X", uint32(status))
	}
	if signerName == "" {
		signerName = "Verified Signer"
	}
	return signerName, true, nil
}

// VerifyCatalogMemberStrict 通过 Windows 原生 CryptCATAdmin + WinVerifyTrust(WTD_CHOICE_CATALOG)
// 严格校验 memberPath（.inf/.sys/.dll 等）的密码学哈希真实隶属于经签名校验的 catPath 目录文件。
func VerifyCatalogMemberStrict(catPath, memberPath string) (signer string, valid bool, err error) {
	return verifyCatalogMember(catPath, memberPath, true)
}

// VerifyCatalogMemberCached 使用本地吊销缓存校验 memberPath 隶属于 catPath（供离线验证与测试使用）。
func VerifyCatalogMemberCached(catPath, memberPath string) (signer string, valid bool, err error) {
	return verifyCatalogMember(catPath, memberPath, false)
}

func verifyCatalogMember(catPath, memberPath string, strictRevocation bool) (string, bool, error) {
	// 1. 首先校验 .cat 本身的 Authenticode/WHQL 签名合法
	catSigner, ok, err := verifyFileSignature(catPath, strictRevocation)
	if err != nil || !ok {
		return catSigner, false, fmt.Errorf("catalog signature invalid: %w", err)
	}

	// 2. 打开待校验成员文件，分别尝试 SHA256 与 SHA1 计算 SIP/Catalog 成员哈希并匹配 .cat 内部条目
	memberU16, err := windows.UTF16PtrFromString(memberPath)
	if err != nil {
		return "", false, err
	}
	hFile, err := windows.CreateFile(
		memberU16,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return "", false, fmt.Errorf("open catalog member %s: %w", memberPath, err)
	}
	defer windows.CloseHandle(hFile)

	catU16, err := windows.UTF16PtrFromString(catPath)
	if err != nil {
		return "", false, err
	}

	var lastErr error
	for _, alg := range []string{"SHA256", "SHA1"} {
		hCatAdmin, hashBytes, herr := calcCatalogFileHash(hFile, alg)
		if herr != nil {
			lastErr = herr
			continue
		}
		tag, found := findCatalogMemberTagByDigest(catU16, hashBytes)
		if !found {
			_, _, _ = procCryptCATAdminReleaseContext.Call(uintptr(hCatAdmin), 0)
			lastErr = fmt.Errorf("member %s (%s=%s) is not listed in signed catalog %s",
				memberPath, alg, strings.ToUpper(hex.EncodeToString(hashBytes)), catPath)
			continue
		}
		tagU16, terr := windows.UTF16PtrFromString(tag)
		if terr != nil {
			_, _, _ = procCryptCATAdminReleaseContext.Call(uintptr(hCatAdmin), 0)
			lastErr = terr
			continue
		}
		ci := winTrustCatalogInfo{
			cbStruct:             uint32(unsafe.Sizeof(winTrustCatalogInfo{})),
			dwCatalogVersion:     0,
			pcwszCatalogFilePath: catU16,
			pcwszMemberTag:       tagU16,
			pcwszMemberFilePath:  memberU16,
			hMemberFile:          hFile,
			pbCalculatedFileHash: &hashBytes[0],
			cbCalculatedFileHash: uint32(len(hashBytes)),
			hCatAdmin:            hCatAdmin,
		}
		provFlags := uint32(wtdCacheOnlyURLRetrieval)
		revChecks := uint32(0)
		if strictRevocation {
			provFlags = wtdRevocationExcludeRoot
			revChecks = wtdRevokeWholeChain
		}
		data := winTrustData{
			cbStruct:            uint32(unsafe.Sizeof(winTrustData{})),
			dwUIChoice:          wtdUINone,
			fdwRevocationChecks: revChecks,
			dwUnionChoice:       wtdChoiceCatalog,
			pUnion:              unsafe.Pointer(&ci),
			dwStateAction:       wtdStateActionVerify,
			dwProvFlags:         provFlags,
			dwUIContext:         wtdUIContextInstall,
		}
		status, _, _ := procWinVerifyTrust.Call(
			0,
			uintptr(unsafe.Pointer(&winTrustActionGenericVerifyV2)),
			uintptr(unsafe.Pointer(&data)),
		)
		sName := extractSignerDisplayName(data.hWVTStateData)
		data.dwStateAction = wtdStateActionClose
		_, _, _ = procWinVerifyTrust.Call(
			0,
			uintptr(unsafe.Pointer(&winTrustActionGenericVerifyV2)),
			uintptr(unsafe.Pointer(&data)),
		)
		_, _, _ = procCryptCATAdminReleaseContext.Call(uintptr(hCatAdmin), 0)
		if status == 0 {
			if sName == "" {
				sName = catSigner
			}
			return sName, true, nil
		}
		lastErr = fmt.Errorf("WinVerifyTrust(catalog member %s) failed: 0x%08X", memberPath, uint32(status))
	}
	if lastErr == nil {
		lastErr = errors.New("catalog member verification failed")
	}
	return "", false, lastErr
}

func calcCatalogFileHash(hFile windows.Handle, hashAlg string) (windows.Handle, []byte, error) {
	algU16, err := windows.UTF16PtrFromString(hashAlg)
	if err != nil {
		return 0, nil, err
	}
	var hCatAdmin windows.Handle
	r, _, callErr := procCryptCATAdminAcquireContext2.Call(
		uintptr(unsafe.Pointer(&hCatAdmin)),
		uintptr(unsafe.Pointer(&driverActionVerifyGUID)),
		uintptr(unsafe.Pointer(algU16)),
		0,
		0,
	)
	if r == 0 || hCatAdmin == 0 {
		return 0, nil, fmt.Errorf("CryptCATAdminAcquireContext2(%s) failed: %v", hashAlg, callErr)
	}
	var hashLen uint32
	_, _, _ = procCryptCATAdminCalcHashFromFile2.Call(
		uintptr(hCatAdmin),
		uintptr(hFile),
		uintptr(unsafe.Pointer(&hashLen)),
		0,
		0,
	)
	if hashLen == 0 || hashLen > 128 {
		_, _, _ = procCryptCATAdminReleaseContext.Call(uintptr(hCatAdmin), 0)
		return 0, nil, fmt.Errorf("CryptCATAdminCalcHashFromFileHandle2(%s) invalid length %d", hashAlg, hashLen)
	}
	buf := make([]byte, hashLen)
	r2, _, err2 := procCryptCATAdminCalcHashFromFile2.Call(
		uintptr(hCatAdmin),
		uintptr(hFile),
		uintptr(unsafe.Pointer(&hashLen)),
		uintptr(unsafe.Pointer(&buf[0])),
		0,
	)
	if r2 == 0 {
		_, _, _ = procCryptCATAdminReleaseContext.Call(uintptr(hCatAdmin), 0)
		return 0, nil, fmt.Errorf("CryptCATAdminCalcHashFromFileHandle2(%s) failed: %v", hashAlg, err2)
	}
	return hCatAdmin, buf[:hashLen], nil
}

func findCatalogMemberTagByDigest(catU16 *uint16, wantDigest []byte) (string, bool) {
	hCatRaw, _, _ := procCryptCATOpen.Call(uintptr(unsafe.Pointer(catU16)), 0, 0, 0, 0)
	hCat := windows.Handle(hCatRaw)
	if hCat == 0 || hCat == windows.InvalidHandle {
		return "", false
	}
	defer procCryptCATClose.Call(uintptr(hCat))

	var prev uintptr
	for {
		next, _, _ := procCryptCATEnumerateMember.Call(uintptr(hCat), prev)
		if next == 0 {
			return "", false
		}
		prev = next
		member := *(*(*cryptCatMember))(unsafe.Pointer(&next))
		if member == nil || member.pIndirectData == nil || member.pIndirectData.digest.pbData == nil {
			continue
		}
		n := int(member.pIndirectData.digest.cbData)
		if n != len(wantDigest) || n <= 0 {
			continue
		}
		got := unsafe.Slice(member.pIndirectData.digest.pbData, n)
		if bytes.Equal(got, wantDigest) {
			if member.pwszReferenceTag != nil {
				return windows.UTF16PtrToString(member.pwszReferenceTag), true
			}
			return strings.ToUpper(hex.EncodeToString(wantDigest)), true
		}
	}
}

func extractSignerDisplayName(stateData windows.Handle) string {
	if stateData == 0 {
		return ""
	}
	provData, _, _ := procWTHelperProvDataFromSD.Call(uintptr(stateData))
	if provData == 0 {
		return ""
	}
	sgnrPtr, _, _ := procWTHelperGetProvSigner.Call(provData, 0, 0, 0)
	if sgnrPtr == 0 {
		return ""
	}
	sgnr := *(*(*cryptProviderSgnr))(unsafe.Pointer(&sgnrPtr))
	if sgnr.csCertChain == 0 || sgnr.pasCertChain == nil {
		return ""
	}
	certWrap := sgnr.pasCertChain
	if certWrap.pCert == nil {
		return ""
	}
	buf := make([]uint16, 256)
	n, _, _ := procCertGetNameStringW.Call(
		uintptr(unsafe.Pointer(certWrap.pCert)),
		certNameSimpleDisplayType,
		0,
		0,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	if n <= 1 {
		return ""
	}
	return strings.TrimSpace(windows.UTF16ToString(buf))
}
