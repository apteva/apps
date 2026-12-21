# Executed over the authenticated management session. Only the "start" action
# receives secrets, via stdin. All control files live outside writable app data.
use strict;
use warnings;
use JSON::PP;
use Fcntl qw(:DEFAULT :flock);
use File::Path qw(remove_tree);
use Encode qw(decode);
use Time::HiRes qw(sleep);
umask 0077;

my $a = decode_json(shift);
my ($action,$base,$root,$unit,$user,$owner,$exe) = @$a{qw(action base root unit user owner exe)};
my $domain = 'system';
my $plist = "$root/.job.plist";
my $data = "$base/data";
my $label = "$domain/$unit";
my $ctl = '/bin/launchctl';
my $privileged = 0;
die "management privileges required" unless $> == $privileged;

sub capture {
    my $pid = open(my $fh, '-|');
    die "cannot run command" unless defined $pid;
    if (!$pid) {
        open STDERR, '>', '/dev/null' or die "stderr";
        exec {$_[0]} @_ or die "exec";
    }
    local $/;
    my $out = <$fh> // '';
    close $fh;
    die "command interrupted" if $? < 0 || ($? & 127);
    return ($out, $? >> 8);
}
sub checked {
    my ($out,$rc) = capture(@_);
    die "host check failed" if $rc;
    return $out;
}
sub read_file {
    my ($path) = @_;
    sysopen(my $fh,$path,O_RDONLY|O_NOFOLLOW) or die "missing control file";
    die "invalid control file" unless -f $fh && -s $fh <= 4096;
    local $/;
    return scalar <$fh>;
}
sub atomic_file {
    my ($path,$body,$mode,$uid) = @_;
    my $tmp = "$path.tmp.$$";
    sysopen(my $fh,$tmp,O_WRONLY|O_CREAT|O_EXCL|O_NOFOLLOW,0600) or die "cannot stage control file";
    print $fh $body or die "control write failed";
    close $fh or die "control sync failed";
    chmod $mode,$tmp or die "chmod failed";
    chown $uid,-1,$tmp or die "chown failed" if defined $uid;
    rename $tmp,$path or die "control rename failed";
}
sub mark { atomic_file($_[0],$_[1],0600,undef) }
sub owned_dir {
    my ($path,$create) = @_;
    if ($create && !-e $path) {
        mkdir $path,0755 or die "cannot create directory" unless -d $path;
        chmod 0755,$path or die "cannot set mode";
    }
    my @s = lstat $path;
    die "untrusted directory" unless @s && -d _ && $s[4] == $privileged && !($s[2]&0022);
}
sub lock_file {
    sysopen(my $fh,$_[0],O_RDWR|O_CREAT|O_NOFOLLOW,0600) or die "cannot lock";
    flock($fh,LOCK_EX) or die "lock failed";
    return $fh;
}

# A dedicated, hidden, login-disabled identity per installation. Serialize UID
# allocation across backend sessions. Never adopt an existing unrelated user.
sub service_uid {
    my ($allow_create) = @_;
    my $account_lock = lock_file('/Library/Apteva/native/.accounts');
    my $receipt = "$base/.uid";
    my $uid;
    if (-f $receipt) {
        $uid = read_file($receipt);
        die "bad account receipt" unless $uid =~ /\A[0-9]{5}\z/;
    } elsif ($allow_create && !defined getpwnam($user)) {
        $uid = 40000;
        $uid++ while $uid < 60000 && defined getpwuid($uid);
        die "no free service uid" if $uid >= 60000;
        mark($receipt,"$uid");
    } else { die "unowned account" }
    my $path = "/Users/$user";
    if ($allow_create && !defined getpwnam($user)) {
        die "service uid occupied" if defined getpwuid($uid);
        checked('/usr/bin/dscl','.','-create',$path);
        for my $field (['IsHidden','1'],['UserShell','/usr/bin/false'],
                       ['Password','*'],['NFSHomeDirectory',$data],
                       ['PrimaryGroupID','-2'],['UniqueID',"$uid"]) {
            checked('/usr/bin/dscl','.','-create',$path,@$field);
        }
    }
    my @account = getpwnam($user);
    die "service identity changed" unless @account && $account[2]==$uid &&
        $account[7] eq $data && $account[8] eq '/usr/bin/false' &&
        (getpwuid($uid))[0] eq $user;
    die "administrative account" if checked('/usr/bin/id','-Gn',$user) =~ /\b(?:admin|wheel)\b/;
    return 0+$uid;
}

# launchctl exits with 113 for a missing service. Permission and transport
# errors must never be treated as evidence that a job is gone.
sub job {
    my ($out,$rc) = capture($ctl,'print',$label);
    return undef if $rc==113;
    die "unowned job" if $rc || $out !~ /^\s*path = \Q$plist\E\s*$/m;
    return $out;
}
sub busy {
    my ($uid) = @_;
    my $list = checked('/bin/ps','-axo','uid=,stat=');
    return $list =~ /^\s*\Q$uid\E\s+[^Z\s]/m;
}
sub listeners {
    my ($pid) = @_;
    for my $port (@{$a->{ports}}) {
        my $n = $port->{start};
        my $tcp = $port->{protocol} eq 'tcp';
        my @args = ('/usr/sbin/lsof','-nP','-a','-i'.($tcp?'TCP':'UDP').":$n",'-Fpn');
        push @args,'-sTCP:LISTEN' if $tcp;
        my ($out,$rc) = capture(@args);
        return 0 if $rc>1;
        if (!$pid) { return 0 if $out ne '' || $rc!=1; next }
        my @pids = $out =~ /^p(\d+)$/mg;
        return 0 unless @pids && !grep {$_!=$pid} @pids;
        if ($n==$a->{control} && $tcp) {
            my @names = $out =~ /^n(.+)$/mg;
            return 0 unless @names && !grep {$_ ne "127.0.0.1:$n"} @names;
        }
    }
    return 1;
}
sub verify_package {
    chdir $root or die "missing release";
    checked('/usr/bin/shasum','-a','256','-c','.sha256');
    checked('/usr/bin/codesign','--verify',"$root/$exe");
}
sub output { print encode_json($_[0]); exit 0 }

my $create = $action eq 'prepare' || $action eq 'stop';
my $part = '';
for my $name (grep {length} split m{/},$base) {
    $part .= "/$name";
    next if $part eq '/Library';
    owned_dir($part,$create);
}
my $lock = lock_file("$base/.lock");
owned_dir("$base/releases",$create);
if (!-e $root && $create) {
    owned_dir($root,1);
    mark("$root/.owner",$owner);
}
owned_dir($root,0);
die "owner mismatch" unless read_file("$root/.owner") eq $owner;
my $active = "$base/.active";
my $owns_active = -f $active && read_file($active) eq $unit;

if ($action eq 'prepare') {
    die "retired release" if -e "$root/.stopped" || -e "$root/.start-intent";
    die "job conflict" if defined job();
    my $uid = service_uid(1);
    if (!-e $data) {
        mkdir $data,0700 or die "data mkdir";
        chown $uid,-1,$data or die "data owner";
    }
    my @s = lstat $data;
    die "unsafe data directory" unless @s && -d _ && $s[4]==$uid && !($s[2]&0077);
    # A retry consumes the same verified tar stream. The sender permits only
    # regular files at normalized relative paths and supplies .sha256 itself.
    umask 0022;
    checked('/usr/bin/tar','-xf','-','-C',$root);
    umask 0077;
    chmod 0755,"$root/$exe" or die "executable missing";
    verify_package();
    mark("$root/.prepared",$owner);
    exit 0;
}

if ($action eq 'start') {
    die "not prepared" unless -f "$root/.prepared" && !-e "$root/.stopped";
    my $uid = service_uid(0);
    my @s = lstat $data;
    die "unsafe data" unless @s && -d _ && $s[4]==$uid && !($s[2]&0077);
    verify_package();
    exit 0 if $owns_active && -e "$root/.start-intent" && defined job();
    die "previous generation still active" if (-e $active && !$owns_active) || busy($uid);
    die "ambiguous start" if -e "$root/.start-intent" || defined job();
    die "listener conflict" unless listeners(0);
    local $/;
    my $input = decode_json(<STDIN>);
    atomic_file("$root/.environment",encode_json($input->{env}),0400,$uid);
    atomic_file("$root/.launch.pl",$input->{launcher},0444,undef);
    atomic_file("$root/.log",'',0600,$uid);
    my $xml = <<"PLIST";
<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>$unit</string>
<key>UserName</key><string>$user</string>
<key>ProgramArguments</key><array>
<string>/usr/bin/perl</string><string>$root/.launch.pl</string><string>$root/$exe</string>
</array>
<key>WorkingDirectory</key><string>$root</string>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><false/>
<key>ExitTimeOut</key><integer>8</integer>
<key>Umask</key><integer>63</integer>
</dict></plist>
PLIST
    atomic_file($plist,$xml,0644,undef);
    checked('/usr/bin/plutil','-lint',$plist);
    mark($active,$unit);
    mark("$root/.start-intent",$owner);
    checked($ctl,'bootstrap',$domain,$plist);
    exit 0;
}

if ($action eq 'inspect') {
    my $info = job();
    my $obs = {state=>'unknown'};
    my $disk = checked('/bin/df','-Pk',$base);
    $obs->{state_available_bytes} = $1*1024 if $disk =~ /^\S+\s+\d+\s+\d+\s+(\d+)\s/m;
    if (-e "$root/.stopped") {
        $obs->{state}='stopped' if !defined($info) && !$owns_active;
    } elsif (!-e "$root/.start-intent") {
        $obs->{state}= -e "$root/.prepared" ? 'prepared' : 'preparing' unless defined $info;
    } elsif ($owns_active) {
        my $uid = service_uid(0);
        if (defined $info && $info =~ /^\s*pid = (\d+)$/m) {
            my $pid=0+$1;
            my $stats=checked('/bin/ps','-p',"$pid",'-o','uid=,rss=,%cpu=');
            die "unexpected job identity" unless $stats =~ /^\s*\Q$uid\E\s+(\d+)\s+([\d.]+)\s*$/;
            my ($rss,$cpu)=($1*1024,$2);
            my $files=checked('/usr/sbin/lsof','-nP','-a','-p',"$pid",'-d','txt','-Fn');
            if ($files =~ /^n\Q$root\E\/\Q$exe\E$/m && listeners($pid)) {
                $obs->{state}='running';
                $obs->{process}={pid=>$pid,result=>'running'};
                $obs->{process_resources}={rss_bytes=>"$rss",cpu_percent=>"$cpu"};
            }
        } elsif ((!defined($info) || $info =~ /^\s*state = (?:not running|exited|inactive)$/m)
                && !busy($uid) && listeners(0)) {
            $obs->{state}='exited';
            $obs->{process}={pid=>0,result=>'exited'};
            if (defined($info) && $info =~ /^\s*last exit code = (\d+)$/m && $1<=255) {
                $obs->{process}{exit_code}=0+$1;
            }
        }
    }
    output($obs);
}

if ($action eq 'stop') {
    my $info = job();
    if (defined $info) {
        die "not active owner" unless $owns_active && -e "$root/.start-intent";
        checked($ctl,'bootout',$label);
    }
    if ($owns_active) {
        my $uid = service_uid(0);
        # Detached children can outlive a service. Never claim a confirmed
        # stop or start another writer while any such process remains.
        my $until=time+12;
        while (defined job() || busy($uid) || !listeners(0)) {
            die "stop unconfirmed" if time >= $until;
            sleep 0.2;
        }
        unlink $active or die "cannot release ownership";
    }
    unlink "$root/.environment" or die "cannot erase environment" if -e "$root/.environment";
    mark("$root/.stopped",$owner);
    exit 0;
}
if ($action eq 'delete') {
    die "unsafe removal" if $owns_active || defined job() || !-f "$root/.stopped";
    opendir(my $dir,$root) or die "open release";
    for my $item (readdir $dir) {
        next if $item =~ /\A(?:\.|\.\.|\.owner|\.stopped|\.deleted)\z/;
        my $p="$root/$item";
        if (-d $p && !-l $p) {
            remove_tree($p,{error=>\my $errors});
            die "incomplete cleanup" if @$errors;
        } else { unlink $p or die "release cleanup" }
    }
    mark("$root/.deleted",$owner);
    exit 0;
}
if ($action eq 'logs') {
    sysopen(my $fh,"$root/.log",O_RDONLY|O_NOFOLLOW) or die "log unavailable";
    die "bad log" unless -f $fh;
    my $size = -s $fh;
    my $start = $size > 65536 ? $size-65536 : 0;
    my $cursor=$a->{cursor};
    die "invalid cursor" if length($cursor) && $cursor !~ /\A\d{1,10}\z/;
    if (length($cursor) && $cursor >= $start && $cursor <= $size) {
        $start=0+$cursor;
    }
    seek $fh,$start,0 or die "log seek";
    my $buf='';
    read($fh,$buf,65536) // die "log read";
    my @lines=split /\n/,decode('UTF-8',$buf);
    splice @lines,0,@lines-$a->{limit} if @lines>$a->{limit};
    output({lines=>\@lines,cursor=>''.($start+length($buf))});
}
die "unsupported action";
