# Runs as the per-install service identity. Replace the launcher in place so
# launchd reports the actual app PID. Keep the log sink in the same job.
use strict;
use warnings;
use JSON::PP;
use Encode qw(encode);
use Fcntl qw(:DEFAULT O_NOFOLLOW);
die "refuse privileged launch" if $> == 0;
my $exe = shift;
umask 0077;
pipe(my $reader,my $writer) or die "pipe";
my $logger = fork();
die "fork" unless defined $logger;
if (!$logger) {
    close $writer;
    sysopen(my $log,'.log',O_WRONLY|O_NOFOLLOW) or die "log";
    my $offset=0;
    while (my $n=sysread($reader,my $buf,16384)) {
        if ($offset+$n > 1048576) {
            truncate($log,0) or die "rotate";
            sysseek($log,0,0) // die "rewind";
            $offset=0;
        }
        syswrite($log,$buf)==$n or die "log write";
        $offset+=$n;
    }
    exit 0;
}
close $reader;
open STDOUT,'>&',$writer or die "stdout";
open STDERR,'>&',$writer or die "stderr";
close $writer;
sysopen(my $fh,'.environment',O_RDONLY|O_NOFOLLOW) or die "environment";
local $/;
my $env=decode_json(<$fh>);
close $fh;
%ENV = map { $_ => encode('UTF-8',$env->{$_}) } keys %$env;
$ENV{HOME}=$ENV{APTEVA_DATA_DIR};
$ENV{PATH}='/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin:/usr/local/bin';
exec {$exe} $exe or die "exec failed";
