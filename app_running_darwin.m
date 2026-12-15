#import <AppKit/AppKit.h>
#import <Security/Security.h>
#include <stdio.h>
#include <string.h>

int nqRunningAppCode(const char *bundleID, char *buffer, size_t capacity) {
    @autoreleasepool {
        NSString *identifier = [NSString stringWithUTF8String:bundleID];
        if (identifier == nil || buffer == NULL || capacity == 0) return -1;
        NSArray<NSRunningApplication *> *apps = [NSRunningApplication runningApplicationsWithBundleIdentifier:identifier];
        if (apps.count == 0) return 1;
        if (apps.count != 1) return 2;
        NSRunningApplication *app = apps.firstObject;
        if (app.processIdentifier <= 0 || app.bundleURL.path.length == 0 || app.executableURL.path.length == 0) return 3;
        NSRunningApplication *current = [NSRunningApplication runningApplicationWithProcessIdentifier:app.processIdentifier];
        if (current == nil || ![current isEqual:app] || ![current.bundleURL.path isEqualToString:app.bundleURL.path] || ![current.executableURL.path isEqualToString:app.executableURL.path]) return 8;
        NSDictionary *attrs = @{(__bridge NSString *)kSecGuestAttributePid: @(app.processIdentifier)};
        SecCodeRef guest = NULL;
        OSStatus status = SecCodeCopyGuestWithAttributes(NULL, (__bridge CFDictionaryRef)attrs, kSecCSDefaultFlags, &guest);
        if (status != errSecSuccess || guest == NULL) return (int)status ?: 4;
        status = SecCodeCheckValidity(guest, kSecCSStrictValidate, NULL);
        if (status != errSecSuccess) { CFRelease(guest); return (int)status; }
        CFDictionaryRef rawInfo = NULL;
        status = SecCodeCopySigningInformation(guest, kSecCSDefaultFlags, &rawInfo);
        CFRelease(guest);
        if (status != errSecSuccess || rawInfo == NULL) return (int)status ?: 5;
        NSDictionary *info = CFBridgingRelease(rawInfo);
        NSString *codeID = info[(__bridge NSString *)kSecCodeInfoIdentifier];
        NSData *unique = info[(__bridge NSString *)kSecCodeInfoUnique];
        if (![codeID isEqualToString:identifier] || ![unique isKindOfClass:[NSData class]] || unique.length == 0) return 6;
        current = [NSRunningApplication runningApplicationWithProcessIdentifier:app.processIdentifier];
        if (current == nil || ![current isEqual:app] || ![current.bundleURL.path isEqualToString:app.bundleURL.path] || ![current.executableURL.path isEqualToString:app.executableURL.path]) return 9;
        NSMutableString *hash = [NSMutableString stringWithCapacity:unique.length * 2];
        const unsigned char *bytes = unique.bytes;
        for (NSUInteger i = 0; i < unique.length; i++) [hash appendFormat:@"%02x", bytes[i]];
        NSString *result = [NSString stringWithFormat:@"%d\n%@\n%@\n%@\n%@", app.processIdentifier, app.bundleURL.path, app.executableURL.path, codeID, hash];
        const char *utf8 = result.UTF8String;
        size_t length = strlen(utf8);
        if (length + 1 > capacity) return 7;
        memcpy(buffer, utf8, length + 1);
        return 0;
    }
}
