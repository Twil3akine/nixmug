#include <errno.h>
#include <sys/stdio.h>
#include <sys/stat.h>
#include <Foundation/Foundation.h>

int nqSwapAppBundles(const char *source, const char *target) {
    struct stat sourceInfo;
    struct stat targetInfo;
    if (lstat(source, &sourceInfo) != 0) return errno;
    if (lstat(target, &targetInfo) != 0) return errno;
    if (!S_ISDIR(sourceInfo.st_mode) || !S_ISDIR(targetInfo.st_mode)) return ENOTDIR;
    if (sourceInfo.st_dev != targetInfo.st_dev) return EXDEV;

    @autoreleasepool {
        NSString *targetPath = [NSString stringWithUTF8String:target];
        NSURL *targetURL = [NSURL fileURLWithPath:targetPath isDirectory:YES];
        NSNumber *supported = nil;
        NSError *error = nil;
        if (![targetURL getResourceValue:&supported forKey:NSURLVolumeSupportsSwapRenamingKey error:&error] || !supported.boolValue) {
            return ENOTSUP;
        }
    }

    if (renamex_np(source, target, RENAME_SWAP) != 0) return errno;
    return 0;
}
