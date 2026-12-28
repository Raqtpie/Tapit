// This fixture exercises only the production queue handoff. It never
// links AppKit or asks the workspace to open or close an application.
#import "../native_reply_darwin.h"
#import <time.h>

static dispatch_time_t deadline(void) {
    return dispatch_time(DISPATCH_TIME_NOW, 5 * NSEC_PER_SEC);
}

int main(void) {
    @autoreleasepool {
        dispatch_queue_t queue = dispatch_get_global_queue(QOS_CLASS_DEFAULT, 0);
        dispatch_group_t tasks = dispatch_group_create();
        dispatch_semaphore_t release = dispatch_semaphore_create(0);

        // A completion arriving before the wait is retained exactly once.
        TapitCodexLaunchReply *immediate = [TapitCodexLaunchReply pending];
        [immediate finish:42];
        [immediate finish:-1];
        if ([immediate waitUntil:DISPATCH_TIME_NOW]!=42 ||
            [immediate waitUntil:DISPATCH_TIME_NOW]!=0) return 1;

        // Let a waiting caller time out, then drain its pool before
        // permitting the captured callback to finish on another queue.
        @autoreleasepool {
            TapitCodexLaunchReply *late = [TapitCodexLaunchReply pending];
            dispatch_group_async(tasks,queue,^{
                if (dispatch_semaphore_wait(release,deadline()) != 0) abort();
                [late finish:77];
            });
            uint64_t cpu=clock_gettime_nsec_np(CLOCK_THREAD_CPUTIME_ID);
            uint64_t wall=clock_gettime_nsec_np(CLOCK_UPTIME_RAW);
            if ([late waitUntil:dispatch_time(DISPATCH_TIME_NOW, 40*NSEC_PER_MSEC)]!=0) return 2;
            wall=clock_gettime_nsec_np(CLOCK_UPTIME_RAW)-wall;
            cpu=clock_gettime_nsec_np(CLOCK_THREAD_CPUTIME_ID)-cpu;
            if (wall < 30*NSEC_PER_MSEC || cpu > wall/2) return 3;
        }
        dispatch_semaphore_signal(release);
        if (dispatch_group_wait(tasks,deadline()) != 0) return 4;

        // Two concurrent completions stress the first-result rule. The
        // winning value can vary. No second signal can remain queued.
        for (int i=0; i<512; i++) {
            @autoreleasepool {
                TapitCodexLaunchReply *reply = [TapitCodexLaunchReply pending];
                dispatch_group_async(tasks, queue, ^{ [reply finish:23]; });
                dispatch_group_async(tasks, queue, ^{ [reply finish:-1]; });
                int result=[reply waitUntil:deadline()];
                if (result!=23 && result!=-1) return 5;
                if (dispatch_group_wait(tasks,deadline()) != 0) return 6;
                if ([reply waitUntil:DISPATCH_TIME_NOW]!=0) return 7;
            }
        }
#if !__has_feature(objc_arc)
        dispatch_release(tasks);
        dispatch_release(release);
#endif
    }
    return 0;
}
