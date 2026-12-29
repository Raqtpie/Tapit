//go:build darwin && cgo

#import <AppKit/AppKit.h>
#import "native_reply_darwin.h"
#import <CoreGraphics/CoreGraphics.h>
#import <libproc.h>
#import <sys/sysctl.h>
#import <unistd.h>
#import <string.h>
#import <math.h>

static NSString *const appID=@"com.openai.codex";
static NSString *const appPath=@"/Applications/ChatGPT.app";
// NSRunningApplication caches changing properties across a run-loop turn.
// Drain a pending event once, without depending on a run loop as a timer:
// the Go caller may be on a worker thread with no input sources.
static void refreshWorkspace(void) {
    (void)CFRunLoopRunInMode(kCFRunLoopDefaultMode, 0, true);
}
static NSRunningApplication *single(NSString *identifier) {
    NSArray *apps=[NSRunningApplication runningApplicationsWithBundleIdentifier:identifier];
    return apps.count==1 ? apps.firstObject : nil;
}
static double birth(pid_t pid) {
    struct proc_bsdinfo info={0};
    if (pid<=0 || proc_pidinfo(pid,PROC_PIDTBSDINFO,0,&info,sizeof(info))!=sizeof(info)
        || info.pbi_uid!=getuid()) return 0;
    return info.pbi_start_tvsec + info.pbi_start_tvusec/1000000.0;
}
long long tapitBoot(void) {
    struct timeval tv={0};
    size_t n=sizeof(tv);
    return sysctlbyname("kern.boottime",&tv,&n,NULL,0)==0 ? tv.tv_sec : 0;
}
// Query elapsed times only. Never install an event tap, read keys or request AX.
static BOOL quiet(double duration) {
    CGEventType kinds[]={kCGEventKeyDown,kCGEventLeftMouseDown,kCGEventRightMouseDown,
                        kCGEventOtherMouseDown,kCGEventScrollWheel};
    for (size_t i=0;i<sizeof(kinds)/sizeof(kinds[0]);i++) {
        double seconds=CGEventSourceSecondsSinceLastEventType(kCGEventSourceStateCombinedSessionState,kinds[i]);
        if (!isfinite(seconds) || seconds<duration) return NO;
    }
    return YES;
}
static BOOL original(NSRunningApplication *a) {
    return a && !a.terminated && [a.bundleURL.path isEqualToString:appPath] && birth(a.processIdentifier)>0;
}
int tapitDesktop(void) {
    @autoreleasepool {
        refreshWorkspace();
        NSArray *matches=[NSRunningApplication runningApplicationsWithBundleIdentifier:appID];
        if (!matches.count) return 0;
        NSRunningApplication *a=matches.firstObject;
        return matches.count==1 && original(a) ? a.processIdentifier : -1;
    }
}
static BOOL restoredWindow(NSRunningApplication *a) {
    double start=birth(a.processIdentifier);
    double dock=birth(single(@"com.apple.dock").processIdentifier);
    double age=[NSDate date].timeIntervalSince1970-start;
    if (!start || !dock || start>dock || dock-start>12 || age<1 || age>115 ||
        NSProcessInfo.processInfo.systemUptime>180) return NO;
    return !a.active && ![NSWorkspace.sharedWorkspace.frontmostApplication.bundleIdentifier isEqual:appID]
        && quiet(age);
}
// 0: explicit reconnect, 1: system login restore, 2: verified live upgrade.
int tapitQuit(int pid,int mode) {
    BOOL restored=mode==1;
    @autoreleasepool {
        NSRunningApplication *a=single(appID);
        if (!original(a) || a.processIdentifier!=pid) return 0;
        const double started = birth(pid);
        if (!started) return 0;
        if (!a.finishedLaunching || (restored && ([NSDate date].timeIntervalSince1970-birth(pid)<1.0
            || !single(@"com.apple.dock")))) return -2;
        if (restored) {
            if (!restoredWindow(a)) return 0;
            [NSThread sleepForTimeInterval:0.45];
            refreshWorkspace();
            if (!original(a) || !restoredWindow(a) || single(appID).processIdentifier!=pid) return 0;
        }
        if (mode==2 && !quiet(6.0)) return -2;
        if (birth(pid) != started || ![a terminate]) return 0;
        // Pace normal termination even when this thread has no run-loop
        // sources. A cached AppKit object alone cannot prove process exit.
        for (int i=0; i<=100; i++) {
            double observed = birth(pid);
            if (observed && observed != started) return 0;
            // LaunchServices can lag the actual exit. Do not lose the
            // remaining wait budget because the first lookup is stale.
            if ((a.terminated || !observed) && tapitDesktop()==0) return 1;
            if (i==100) break;
            [NSThread sleepForTimeInterval:0.10];
            refreshWorkspace();
        }
        return 0;
    }
}
int tapitOpen(const char *environment,int foreground) {
    @autoreleasepool {
        if (tapitDesktop()!=0) return 0;
        NSWorkspace *workspace=[NSWorkspace sharedWorkspace];
        NSWorkspaceOpenConfiguration *cfg=[NSWorkspaceOpenConfiguration configuration];
        NSRunningApplication *front=workspace.frontmostApplication;
        cfg.activates=foreground || (quiet(3.0) && (!front ||
            [front.bundleIdentifier isEqual:@"com.apple.finder"] ||
            front.activationPolicy!=NSApplicationActivationPolicyRegular));
        if (environment && *environment) {
            NSData *data = [NSData dataWithBytes:environment length:strlen(environment)];
            id vars = [NSJSONSerialization JSONObjectWithData:data options:0 error:NULL];
            if (![vars isKindOfClass:[NSDictionary class]]) return 0;
            cfg.environment = vars;
        }
        TapitCodexLaunchReply *reply = [TapitCodexLaunchReply pending];
        dispatch_time_t deadline = dispatch_time(DISPATCH_TIME_NOW, 18 * NSEC_PER_SEC);
        [workspace openApplicationAtURL:[NSURL fileURLWithPath:appPath] configuration:cfg
             completionHandler:^(NSRunningApplication *app,NSError *error) {
                 @autoreleasepool {
                     [reply finish:(!error && original(app)) ? app.processIdentifier : -1];
                 }
             }];
        return [reply waitUntil:deadline];
    }
}

// Enumerate only this parent's children. Do not inspect arguments or environments.
int tapitChildren(int parent, int *children, int capacity) {
    errno=0;
    int bytes=proc_listpids(PROC_PPID_ONLY,(uint32_t)parent,children,capacity*sizeof(pid_t));
    if (bytes<0 || (bytes==0 && errno!=0) || bytes%sizeof(pid_t)!=0) return -1;
    return bytes/sizeof(pid_t);
}
int tapitChildKind(int parent, int pid) {
    struct proc_bsdshortinfo info={0};
    errno=0;
    if (proc_pidinfo(pid,PROC_PIDT_SHORTBSDINFO,0,&info,sizeof(info))!=sizeof(info))
        return errno==ESRCH ? 0 : -1;
    if (info.pbsi_ppid!=(uint32_t)parent || info.pbsi_pid!=(uint32_t)pid) return 0;
    if (info.pbsi_uid!=getuid()) return -1;
    return strncmp(info.pbsi_comm,"codex",sizeof(info.pbsi_comm))==0 ? 2 : 1;
}

// Match a *connected* Unix stream at the registered address, not just a
// listener or a same-named file. Only compare opaque kernel socket handles.
// A descriptor can disappear while enumerating it. Never infer a connection
// from an incomplete read or fall back to command lines or environment data.
struct tapitPair { uint64_t local, peer; };
static int unixPairs(int pid, const char *path, int server, struct tapitPair *pairs, int capacity) {
    struct proc_fdinfo fds[4096];
    int bytes = proc_pidinfo(pid, PROC_PIDLISTFDS, 0, fds, sizeof(fds));
    if (bytes <= 0 || bytes >= sizeof(fds) || bytes % sizeof(fds[0])) return 0;
    int count = 0;
    for (int i = 0; i < bytes / sizeof(fds[0]); i++) {
        if (fds[i].proc_fdtype != PROX_FDTYPE_SOCKET) continue;
        struct socket_fdinfo info = {0};
        if (proc_pidfdinfo(pid, fds[i].proc_fd, PROC_PIDFDSOCKETINFO, &info, sizeof(info)) != sizeof(info)) continue;
        const struct socket_info *s = &info.psi;
        if (s->soi_family != AF_UNIX || s->soi_type != SOCK_STREAM || s->soi_kind != SOCKINFO_UN) continue;
        const struct un_sockinfo *u = &s->soi_proto.pri_un;
        if (!s->soi_so || !u->unsi_conn_so) continue;
        const struct sockaddr_un *addr = server ? &u->unsi_addr.ua_sun : &u->unsi_caddr.ua_sun;
        if (addr->sun_family != AF_UNIX || strlen(path) >= sizeof(addr->sun_path) ||
            strncmp(addr->sun_path, path, sizeof(addr->sun_path)) != 0) continue;
        if (count == capacity) return 0;
        pairs[count++] = (struct tapitPair){s->soi_so, u->unsi_conn_so};
    }
    return count;
}
int tapitUnixPeer(int client, int service, const char *path) {
    if (client <= 1 || service <= 1 || client == service || !path || *path != '/') return 0;
    struct tapitPair left[64], right[64];
    int n = unixPairs(client, path, 0, left, 64);
    if (!n) return 0;
    int m = unixPairs(service, path, 1, right, 64);
    for (int i = 0; i < n; i++) {
        for (int j = 0; j < m; j++) {
            if (left[i].local == right[j].peer && left[i].peer == right[j].local) return 1;
        }
    }
    return 0;
}
