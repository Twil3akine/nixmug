#include <Foundation/Foundation.h>
#include <CoreServices/CoreServices.h>

int nqSetQuarantine(const char *path, const char *sourceURL) {
    @autoreleasepool {
        NSString *filePath = [NSString stringWithUTF8String:path];
        NSString *origin = [NSString stringWithUTF8String:sourceURL];
        if (filePath == nil || origin == nil) return -1;
        NSURL *url = [NSURL fileURLWithPath:filePath];
        NSDictionary *properties = @{
            (__bridge NSString *)kLSQuarantineAgentNameKey: @"NixMug",
            (__bridge NSString *)kLSQuarantineTypeKey: (__bridge NSString *)kLSQuarantineTypeWebDownload,
            (__bridge NSString *)kLSQuarantineOriginURLKey: origin,
        };
        NSError *error = nil;
        if (![url setResourceValue:properties forKey:NSURLQuarantinePropertiesKey error:&error]) {
            return error != nil ? (int)[error code] : -2;
        }
        return 0;
    }
}
