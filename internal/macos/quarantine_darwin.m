#include <Foundation/Foundation.h>
#include <CoreServices/CoreServices.h>
#include <errno.h>
#include <sys/stdio.h>

int nqSetQuarantine(const char *path, const char *sourceURL) {
    @autoreleasepool {
        NSString *filePath = [NSString stringWithUTF8String:path];
        NSString *origin = [NSString stringWithUTF8String:sourceURL];
        if (filePath == nil || origin == nil) return -1;
        NSURL *url = [NSURL fileURLWithPath:filePath];
        NSURLComponents *originComponents = [NSURLComponents componentsWithString:origin];
        NSString *scheme = originComponents.scheme.lowercaseString;
        CFStringRef quarantineType = NULL;
        if ([scheme isEqualToString:@"https"] && originComponents.host.length > 0) {
            quarantineType = kLSQuarantineTypeWebDownload;
        } else if ([scheme isEqualToString:@"file"] && originComponents.host.length == 0 && [originComponents.path hasPrefix:@"/"]) {
            quarantineType = kLSQuarantineTypeOtherDownload;
        } else {
            return -3;
        }
        NSDictionary *properties = @{
            (__bridge NSString *)kLSQuarantineAgentNameKey: @"NixMug",
            (__bridge NSString *)kLSQuarantineTypeKey: (__bridge NSString *)quarantineType,
            (__bridge NSString *)kLSQuarantineOriginURLKey: origin,
        };
        NSError *error = nil;
        if (![url setResourceValue:properties forKey:NSURLQuarantinePropertiesKey error:&error]) {
            return error != nil ? (int)[error code] : -2;
        }
        return 0;
    }
}

int nqPublishNoReplace(const char *source, const char *target) {
    if (renamex_np(source, target, RENAME_EXCL) == 0) return 0;
    return errno;
}
