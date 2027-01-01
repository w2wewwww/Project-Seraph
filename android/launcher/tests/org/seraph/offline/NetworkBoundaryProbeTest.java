package org.seraph.offline;

import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;

/** Host fixture for activation order and fail-closed boundary gating. */
public final class NetworkBoundaryProbeTest {
    private static final List<String> EXPECTED = Arrays.asList("tcp:18443", "tcp:18767");
    private static int checks;

    public static void main(String[] args) throws Exception {
        FakeOperations success = new FakeOperations(-1);
        String report = NetworkBoundaryProbe.run(success);
        require(success.calls.equals(EXPECTED), "positive probe order changed");
        require(report.contains("passed checks=2") && report.contains("external_network=allowed"),
                "positive report missing completion");
        checks += 2;

        FakeOperations online = new FakeOperations(-1);
        String onlineReport = NetworkBoundaryProbe.run(online, true);
        require(online.calls.equals(EXPECTED), "online probe order changed");
        require(onlineReport.contains("passed checks=2") && onlineReport.contains("external_network=allowed"),
                "online report missing CDN completion");
        checks += 2;

        for (int index = 0; index < EXPECTED.size(); index++) {
            FakeOperations failure = new FakeOperations(index);
            try {
                NetworkBoundaryProbe.run(failure);
                throw new AssertionError("failed probe stage was accepted: " + EXPECTED.get(index));
            } catch (NetworkBoundaryProbe.Failure expected) {
                require(expected.stage().endsWith("_fixture_failure"), "failure stage was not fixed");
                require(failure.calls.size() == index + 1, "probe continued after failure");
                checks += 2;
            }
        }

        try {
            NetworkBoundaryProbe.run(null);
            throw new AssertionError("missing probe operations were accepted");
        } catch (NetworkBoundaryProbe.Failure expected) {
            require(expected.stage().equals("probe_unavailable"), "missing probe reason changed");
            checks++;
        }
        System.out.println("network boundary gate fixture passed checks=" + checks);
    }

    private static void require(boolean condition, String message) {
        if (!condition) throw new AssertionError(message);
    }

    private static final class FakeOperations implements NetworkBoundaryProbe.Operations {
        private final int failAt;
        private final List<String> calls = new ArrayList<>();

        FakeOperations(int failAt) { this.failAt = failAt; }

        private void check(String call, String stage) throws NetworkBoundaryProbe.Failure {
            int index = calls.size();
            calls.add(call);
            if (index == failAt) throw new NetworkBoundaryProbe.Failure(stage + "_fixture_failure");
        }

        @Override public void allowLoopbackTcp(int port, String stage) throws NetworkBoundaryProbe.Failure {
            check("tcp:" + port, stage);
        }
        @Override public boolean allowOfficialCdnTcp(String host, String stage) throws NetworkBoundaryProbe.Failure {
            check("cdn:443", stage);
            return true;
        }
        @Override public void denyOtherLoopbackTcp(String stage) throws NetworkBoundaryProbe.Failure {
            check("tcp:other", stage);
        }
        @Override public void denyLoopbackIpv6Tcp(String stage) throws NetworkBoundaryProbe.Failure {
            check("tcp:ipv6", stage);
        }
        @Override public void denyLoopbackIpv4Udp(String stage) throws NetworkBoundaryProbe.Failure {
            check("udp:ipv4", stage);
        }
        @Override public void denyLoopbackIpv6Udp(String stage) throws NetworkBoundaryProbe.Failure {
            check("udp:ipv6", stage);
        }
    }
}
