//go:build darwin && cgo

package keychain

/*
#cgo LDFLAGS: -framework CoreFoundation -framework Security
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>
#include <stdlib.h>

static CFMutableDictionaryRef credentialQuery(const char *service, const char *account) {
    CFStringRef svc = CFStringCreateWithCString(NULL, service, kCFStringEncodingUTF8);
    CFStringRef acc = CFStringCreateWithCString(NULL, account, kCFStringEncodingUTF8);
    CFMutableDictionaryRef query = NULL;
    if (svc != NULL && acc != NULL) {
        query = CFDictionaryCreateMutable(NULL, 0, &kCFTypeDictionaryKeyCallBacks,
                                         &kCFTypeDictionaryValueCallBacks);
        if (query != NULL) {
            CFDictionarySetValue(query, kSecClass, kSecClassGenericPassword);
            CFDictionarySetValue(query, kSecAttrService, svc);
            CFDictionarySetValue(query, kSecAttrAccount, acc);
        }
    }
    if (svc != NULL) CFRelease(svc);
    if (acc != NULL) CFRelease(acc);
    return query;
}

static OSStatus readCredential(const char *service, const char *account, CFDataRef *result) {
    CFMutableDictionaryRef query = credentialQuery(service, account);
    if (query == NULL) return errSecParam;
    CFDictionarySetValue(query, kSecReturnData, kCFBooleanTrue);
    CFDictionarySetValue(query, kSecMatchLimit, kSecMatchLimitOne);
    CFTypeRef found = NULL;
    OSStatus status = SecItemCopyMatching(query, &found);
    CFRelease(query);
    if (status == errSecSuccess && found != NULL && CFGetTypeID(found) == CFDataGetTypeID()) {
        *result = (CFDataRef)found;
        return status;
    }
    if (found != NULL) CFRelease(found);
    return status == errSecSuccess ? errSecDecode : status;
}

static OSStatus writeCredential(const char *service, const char *account, const void *secret, CFIndex length) {
    CFMutableDictionaryRef query = credentialQuery(service, account);
    if (query == NULL) return errSecParam;
    CFDataRef value = CFDataCreate(NULL, secret, length);
    if (value == NULL) {
        CFRelease(query);
        return errSecAllocate;
    }
    CFDictionarySetValue(query, kSecValueData, value);
    OSStatus status = SecItemAdd(query, NULL);
    if (status == errSecDuplicateItem) {
        CFDictionaryRemoveValue(query, kSecValueData);
        const void *keys[] = {kSecValueData};
        const void *values[] = {value};
        CFDictionaryRef update = CFDictionaryCreate(NULL, keys, values, 1,
                                                     &kCFTypeDictionaryKeyCallBacks,
                                                     &kCFTypeDictionaryValueCallBacks);
        if (update != NULL) {
            status = SecItemUpdate(query, update);
            CFRelease(update);
        } else {
            status = errSecAllocate;
        }
    }
    CFRelease(value);
    CFRelease(query);
    return status;
}

static OSStatus deleteCredential(const char *service, const char *account) {
    CFMutableDictionaryRef query = credentialQuery(service, account);
    if (query == NULL) return errSecParam;
    OSStatus status = SecItemDelete(query);
    CFRelease(query);
    return status;
}
*/
import "C"

import (
	"fmt"
	"strings"
	"unsafe"
)

type macStore struct{ service string }

func New(service string) Store     { return macStore{service: service} }
func (s macStore) Available() bool { return validLabel(s.service) }

func validLabel(value string) bool { return value != "" && !strings.ContainsRune(value, 0) }

func statusError(status C.OSStatus) error {
	switch status {
	case C.errSecSuccess:
		return nil
	case C.errSecItemNotFound:
		return ErrNotFound
	default:
		return fmt.Errorf("%w (status %d)", ErrUnavailable, status)
	}
}

func (s macStore) Get(account string) (string, error) {
	if !s.Available() || !validLabel(account) {
		return "", ErrUnavailable
	}
	svc, acc := C.CString(s.service), C.CString(account)
	defer C.free(unsafe.Pointer(svc))
	defer C.free(unsafe.Pointer(acc))
	var data C.CFDataRef
	if err := statusError(C.readCredential(svc, acc, &data)); err != nil {
		return "", err
	}
	defer C.CFRelease(C.CFTypeRef(data))
	length := C.CFDataGetLength(data)
	if length < 1 || length > 1<<20 {
		return "", ErrUnavailable
	}
	return string(C.GoBytes(unsafe.Pointer(C.CFDataGetBytePtr(data)), C.int(length))), nil
}

func (s macStore) Put(account, value string) error {
	if !s.Available() || !validLabel(account) || value == "" || len(value) > 1<<20 {
		return ErrUnavailable
	}
	svc, acc := C.CString(s.service), C.CString(account)
	defer C.free(unsafe.Pointer(svc))
	defer C.free(unsafe.Pointer(acc))
	return statusError(C.writeCredential(svc, acc, unsafe.Pointer(unsafe.StringData(value)), C.CFIndex(len(value))))
}

func (s macStore) Delete(account string) error {
	if !s.Available() || !validLabel(account) {
		return ErrUnavailable
	}
	svc, acc := C.CString(s.service), C.CString(account)
	defer C.free(unsafe.Pointer(svc))
	defer C.free(unsafe.Pointer(acc))
	err := statusError(C.deleteCredential(svc, acc))
	if err == ErrNotFound {
		return nil
	}
	return err
}
