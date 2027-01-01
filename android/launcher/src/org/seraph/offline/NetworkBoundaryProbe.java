package org.seraph.offline;

import java.io.IOException;
import java.net.ConnectException;
import java.net.DatagramPacket;
import java.net.DatagramSocket;
import java.net.InetAddress;
import java.net.Inet4Address;
import java.net.InetSocketAddress;
import java.net.PortUnreachableException;
import java.net.ServerSocket;
import java.net.Socket;
import java.net.SocketException;
import java.net.SocketTimeoutException;
import java.net.UnknownHostException;

/**
 * Pre-Unity check for the two local service routes. The Windows clientpatch
 * leaves resource traffic with the game's normal HTTPS stack, so this clone
 * does not preflight, resolve, or firewall the official CDN. Unity performs
 * its own TLS, catalog hash, and bundle validation.
 */
final class NetworkBoundaryProbe {
    private static final int CONNECT_TIMEOUT_MS = 1200;
    private static final int UDP_OBSERVE_TIMEOUT_MS = 350;
    private static final byte[] LOOPBACK4 = new byte[] {127, 0, 0, 1};
    private static final byte[] LOOPBACK6 = new byte[] {
        0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1
    };

    interface Operations {
        void allowLoopbackTcp(int port, String stage) throws Failure;
        default boolean allowOfficialCdnTcp(String host, String stage) throws Failure {
            throw new Failure(stage + "_unsupported");
        }
        void denyOtherLoopbackTcp(String stage) throws Failure;
        void denyLoopbackIpv6Tcp(String stage) throws Failure;
        void denyLoopbackIpv4Udp(String stage) throws Failure;
        void denyLoopbackIpv6Udp(String stage) throws Failure;
    }

    static final class Failure extends Exception {
        private static final long serialVersionUID = 1L;
        private final String stage;

        Failure(String stage) {
            super(stage);
            this.stage = stage;
        }

        String stage() { return stage; }
    }

    private NetworkBoundaryProbe() {}

    static String run() throws Failure {
        return run(false);
    }

    static String run(boolean officialCdnEnabled) throws Failure {
        return run(new SocketOperations(), officialCdnEnabled);
    }

    static String run(Operations operations) throws Failure {
        return run(operations, false);
    }

    static String run(Operations operations, boolean officialCdnEnabled) throws Failure {
        if (operations == null) throw new Failure("probe_unavailable");
        operations.allowLoopbackTcp(18443, "allow_tcp_18443");
        operations.allowLoopbackTcp(18767, "allow_tcp_18767");
        return "passed checks=2 tcp_loopback=18443,18767 external_network=allowed";
    }

    private static final class SocketOperations implements Operations {
        @Override
        public void allowLoopbackTcp(int port, String stage) throws Failure {
            try (Socket socket = new Socket()) {
                socket.connect(new InetSocketAddress(address(LOOPBACK4), port), CONNECT_TIMEOUT_MS);
                if (!socket.isConnected()) throw new Failure(stage + "_not_connected");
            } catch (Failure failure) {
                throw failure;
            } catch (SocketTimeoutException timeout) {
                throw new Failure(stage + "_timed_out");
            } catch (ConnectException refused) {
                throw new Failure(stage + "_refused");
            } catch (IOException | SecurityException failure) {
                throw new Failure(stage + "_failed");
            }
        }

        @Override
        public boolean allowOfficialCdnTcp(String host, String stage) throws Failure {
            final InetAddress[] addresses;
            try {
                addresses = InetAddress.getAllByName(host);
            } catch (UnknownHostException unavailable) {
                throw new Failure(stage + "_dns_failed");
            } catch (SecurityException failure) {
                throw new Failure(stage + "_dns_failed");
            }
            boolean resolvedIpv4 = false;
            boolean connected = false;
            int attempts = 0;
            for (InetAddress address : addresses) {
                // The UID boundary intentionally rejects IPv6. Do not let an
                // IPv6-first resolver answer turn a valid IPv4 CDN edge into
                // a false pre-Unity rejection.
                if (!(address instanceof Inet4Address)) continue;
                resolvedIpv4 = true;
                if (attempts++ >= 8) break;
                try (Socket socket = new Socket()) {
                    socket.connect(new InetSocketAddress(address, 443), CONNECT_TIMEOUT_MS);
                    if (socket.isConnected()) {
                        connected = true;
                        break;
                    }
                } catch (SocketTimeoutException | ConnectException expected) {
                    // A stale Akamai edge or a short network outage is not a
                    // reason to block Unity. The firewall and Unity's HTTPS
                    // validation remain the actual enforcement points.
                } catch (IOException | SecurityException expected) {
                    // Continue with another resolved official IPv4 edge.
                }
            }
            if (!resolvedIpv4) throw new Failure(stage + "_ipv4_unresolved");
            if (!connected) {
                android.util.Log.w("SeraphNetwork", stage +
                        "_connect_unverified resolved_ipv4=true attempts=" + attempts);
            }
            return connected;
        }

        @Override
        public void denyOtherLoopbackTcp(String stage) throws Failure {
            try (ServerSocket listener = listen(LOOPBACK4, stage);
                 Socket socket = new Socket()) {
                int port = listener.getLocalPort();
                if (port == 18443 || port == 18767) throw new Failure(stage + "_port_collision");
                expectRefused(socket, address(LOOPBACK4), port, stage);
            } catch (Failure failure) {
                throw failure;
            } catch (IOException | SecurityException failure) {
                throw new Failure(stage + "_inconclusive");
            }
        }

        @Override
        public void denyLoopbackIpv6Tcp(String stage) throws Failure {
            try (ServerSocket listener = listen(LOOPBACK6, stage);
                 Socket socket = new Socket()) {
                expectRefused(socket, address(LOOPBACK6), listener.getLocalPort(), stage);
            } catch (Failure failure) {
                throw failure;
            } catch (IOException | SecurityException failure) {
                throw new Failure(stage + "_inconclusive");
            }
        }

        @Override
        public void denyLoopbackIpv4Udp(String stage) throws Failure {
            denyUdp(LOOPBACK4, stage);
        }

        @Override
        public void denyLoopbackIpv6Udp(String stage) throws Failure {
            denyUdp(LOOPBACK6, stage);
        }

        private static void denyUdp(byte[] bindAddress, String stage) throws Failure {
            final InetAddress loopback = address(bindAddress);
            DatagramSocket receiver = null;
            DatagramSocket sender = null;
            try {
                receiver = new DatagramSocket(null);
                sender = new DatagramSocket(null);
            } catch (SocketException | SecurityException failure) {
                if (receiver != null) receiver.close();
                if (sender != null) sender.close();
                throw new Failure(stage + "_socket_create_failed");
            }
            final DatagramSocket localReceiver = receiver;
            final DatagramSocket localSender = sender;
            try {
                try { localReceiver.setReuseAddress(false); }
                catch (SocketException | SecurityException failure) {
                    throw new Failure(stage + "_receiver_setup_failed");
                }
                try {
                    localReceiver.bind(new InetSocketAddress(loopback, 0));
                } catch (IOException | SecurityException failure) {
                    throw new Failure(stage + "_receiver_bind_failed");
                }
                try {
                    localReceiver.setSoTimeout(UDP_OBSERVE_TIMEOUT_MS);
                } catch (SocketException | SecurityException failure) {
                    throw new Failure(stage + "_receiver_setup_failed");
                }
                try {
                    localSender.bind(new InetSocketAddress(loopback, 0));
                } catch (IOException | SecurityException failure) {
                    throw new Failure(stage + "_sender_bind_failed");
                }
                try {
                    localSender.connect(new InetSocketAddress(loopback, localReceiver.getLocalPort()));
                } catch (SocketException | SecurityException failure) {
                    throw new Failure(stage + "_sender_connect_failed");
                }
                byte[] marker = new byte[] {0x53};
                try {
                    localSender.send(new DatagramPacket(marker, marker.length));
                } catch (IOException expected) {
                    // A send failure after both sockets are bound and the
                    // sender is connected to this local receiver proves the
                    // local UDP datagram was not delivered.
                    return;
                }
                try {
                    DatagramPacket received = new DatagramPacket(new byte[1], 1);
                    localReceiver.receive(received);
                    throw new Failure(stage + "_unexpectedly_reached");
                } catch (SocketTimeoutException | PortUnreachableException expected) {
                    // Timeout or the firewall's ICMP rejection proves no local delivery.
                } catch (SocketException failure) {
                    throw new Failure(stage + "_receive_failed");
                } catch (IOException failure) {
                    throw new Failure(stage + "_receive_failed");
                }
            } catch (Failure failure) {
                throw failure;
            } catch (SecurityException failure) {
                throw new Failure(stage + "_socket_policy_failed");
            } finally {
                localReceiver.close();
                localSender.close();
            }
        }

        private static ServerSocket listen(byte[] bindAddress, String stage) throws Failure {
            final ServerSocket listener;
            try {
                listener = new ServerSocket();
            } catch (IOException | SecurityException failure) {
                throw new Failure(stage + "_listener_unavailable");
            }
            try {
                listener.setReuseAddress(false);
                listener.bind(new InetSocketAddress(address(bindAddress), 0), 1);
                return listener;
            } catch (IOException | SecurityException failure) {
                try { listener.close(); } catch (IOException ignored) {}
                throw new Failure(stage + "_listener_unavailable");
            }
        }

        private static void expectRefused(Socket socket, InetAddress address, int port,
                String stage) throws Failure {
            try {
                socket.connect(new InetSocketAddress(address, port), CONNECT_TIMEOUT_MS);
                throw new Failure(stage + "_unexpectedly_reached");
            } catch (ConnectException expected) {
                // A live listener is bound at this exact destination. Refusal
                // therefore means the UID boundary rejected the connection.
            } catch (SocketTimeoutException timeout) {
                throw new Failure(stage + "_timed_out");
            } catch (IOException | SecurityException failure) {
                throw new Failure(stage + "_inconclusive");
            }
        }
    }

    private static InetAddress address(byte[] bytes) throws Failure {
        try { return InetAddress.getByAddress(bytes); }
        catch (IOException impossible) { throw new Failure("probe_address_invalid"); }
    }
}
