#pragma once

#import <Foundation/Foundation.h>
#import <dispatch/dispatch.h>
#import <stdatomic.h>

// One object per launch. NSWorkspace copies the completion block to a
// concurrent queue, so the reply (including its semaphore) remains alive
// even if the original caller times out and drains its autorelease pool.
@interface TapitCodexLaunchReply : NSObject {
    dispatch_semaphore_t _ready;
    _Atomic(int) _result;
}
+ (instancetype)pending;
- (void)finish:(int)result;
- (int)waitUntil:(dispatch_time_t)deadline;
@end

@implementation TapitCodexLaunchReply
+ (instancetype)pending {
#if __has_feature(objc_arc)
    return [[self alloc] init];
#else
    return [[[self alloc] init] autorelease];
#endif
}

- (instancetype)init {
    self = [super init];
    if (self) {
        atomic_init(&_result, 0);
        _ready = dispatch_semaphore_create(0);
    }
    return self;
}

- (void)finish:(int)result {
    // 0 is reserved for an unobserved response. Accept the first reply only.
    int pending = 0;
    if (atomic_compare_exchange_strong(&_result, &pending, result > 0 ? result : -1)) {
        dispatch_semaphore_signal(_ready);
    }
}

- (int)waitUntil:(dispatch_time_t)deadline {
    if (dispatch_semaphore_wait(_ready, deadline) != 0) return 0;
    return atomic_load(&_result);
}

#if !__has_feature(objc_arc)
- (void)dealloc {
    dispatch_release(_ready);
    [super dealloc];
}
#endif
@end
