Feature: The launcher can keep containers off the local network
  As someone running checks written by others on my own machine
  I want to forbid the local network to the containers cidx starts
  So that a check cannot reach the real machines next to it

  # The engine's ordinary network lets a container reach the LAN gateway and the
  # host's own port 22. `--network public` puts each container in the network of
  # a guard that has already installed the rules. These scenarios judge the very
  # list the guard turns into nftables rules; the same behaviour on a real engine
  # is proved by TestNetworkPublicOnARealEngine (internal/commands).

  Rule: Only public IPv4 addresses are reachable

    Scenario Outline: A public address is reachable
      Given the launcher asks for the "public" network
      Then "<destination>" should be reachable

      Examples:
        | destination      |
        | 1.1.1.1:443      |
        | 140.82.121.4:22  |
        | 100.63.255.255:1 |
        | 172.32.0.1:80    |

    Scenario Outline: An address that is not public is refused
      Given the launcher asks for the "public" network
      Then "<destination>" should be refused

      Examples:
        | destination           |
        | 10.0.0.1:443          |
        | 172.17.0.1:22         |
        | 192.168.1.1:80        |
        | 100.64.0.1:443        |
        | 169.254.169.254:80    |
        | 0.0.0.0:80            |
        | 224.0.0.251:5353      |
        | 255.255.255.255:67    |
        | [fe80::1]:53          |
        | [2606:4700::1111]:443 |

    Scenario: The engine's default DNS server is open on port 53 only
      Given the launcher asks for the "public" network
      And the engine's default DNS server is "192.168.1.53"
      Then "192.168.1.53:53" should be reachable
      And "192.168.1.53:22" should be refused
      And "192.168.1.54:53" should be refused

  Rule: The launcher opens exact destinations

    Scenario: Several destinations are opened
      Given the launcher asks for the "public" network, opening "192.168.1.10:8006,10.0.0.5:22"
      Then "192.168.1.10:8006" should be reachable
      And "10.0.0.5:22" should be reachable
      And "192.168.1.10:22" should be refused
      And "10.0.0.6:22" should be refused

    Scenario Outline: What is not one address and one port is refused
      Given the launcher asks for the "public" network, opening "<destination>"
      Then the network options should be refused, saying "<reason>"

      Examples:
        | destination         | reason                     |
        | proxmox.lan:8006    | expected <ip>:<port>       |
        | 192.168.1.0/24:8006 | expected <ip>:<port>       |
        | 192.168.1.10        | expected <ip>:<port>       |
        | 192.168.1.10:0      | port 0                     |
        | 0.0.0.0:80          | not the address of a single |
        | [fd00::1]:443       | IPv6                       |

    Scenario: Opening a destination without bounding the network is refused
      Given the launcher opens "192.168.1.10:8006" without asking for a network
      Then the network options should be refused, saying "--network public"

    Scenario: Another network name is refused
      Given the launcher asks for the "host" network
      Then the network options should be refused, saying "only accepts"

  Rule: A container declares its need, only the launcher opens it

    Background:
      Given a cidx.toml containing:
        """
        [first]
        containers = ["plain"]

        [second]
        containers = ["proxmox"]

        [pipelines.ci]
        phases = ["first", "second"]

        [containers.plain]
        image = "scenario/image:fixture"
        command = "true"

        [containers.proxmox]
        image = "scenario/image:fixture"
        command = "true"
        network = ["192.168.1.10:8006"]
        """

    Scenario: A need that is not opened stops the target before any container
      Given the launcher asks for the "public" network
      When the target "ci" of that configuration is run
      Then no container should have started
      And the refusal should say "proxmox"
      And the refusal should say "--allow-destination 192.168.1.10:8006"

    Scenario: An opened need lets the target run
      Given the launcher asks for the "public" network, opening "192.168.1.10:8006"
      When the target "ci" of that configuration is run
      Then the containers started should be "plain,proxmox"

    Scenario: Without the option the declaration changes nothing
      When the target "ci" of that configuration is run
      Then the containers started should be "plain,proxmox"
      And no container should have been given a bounded network

  Rule: A private DNS server is a need like another

    Background:
      Given a cidx.toml containing:
        """
        [build]
        containers = ["resolver"]

        [containers.resolver]
        image = "scenario/image:fixture"
        command = "true"
        dns = ["192.168.1.53"]
        """

    Scenario: A private DNS server that is not opened stops the target
      Given the launcher asks for the "public" network
      When the target "build" of that configuration is run
      Then no container should have started
      And the refusal should say "--allow-destination 192.168.1.53:53"

    Scenario: A private DNS server that is opened is used
      Given the launcher asks for the "public" network, opening "192.168.1.53:53"
      When the target "build" of that configuration is run
      Then the containers started should be "resolver"

  Rule: A need that cannot be read is refused with the file

    Scenario: A hostname is not a destination
      Given a cidx.toml containing:
        """
        [build]
        containers = ["cargo-build"]

        [containers.cargo-build]
        network = ["proxmox.lan:8006"]
        """
      When the configuration is validated and "cargo-build" is resolved
      Then the configuration should be refused, saying "expected <ip>:<port>"

  Rule: What the rules cannot bound is said at launch

    Scenario Outline: A container that escapes the bound is named
      Given a cidx.toml containing:
        """
        [build]
        containers = ["escapes"]

        [containers.escapes]
        image = "scenario/image:fixture"
        command = "true"
        <setting>
        """
      And the launcher asks for the "public" network
      When the target "build" of that configuration is run
      Then the containers started should be "escapes"
      And the run should say "does not bound escapes"

      Examples:
        | setting                                                    |
        | privileged = true                                          |
        | volumes = ["/var/run/docker.sock:/var/run/docker.sock"]    |
        | volumes = ["/var/run:/host-run"]                           |

    Scenario: An ordinary container gets no such warning
      Given a cidx.toml containing:
        """
        [build]
        containers = ["plain"]

        [containers.plain]
        image = "scenario/image:fixture"
        command = "true"
        """
      And the launcher asks for the "public" network
      When the target "build" of that configuration is run
      Then the run should not say "does not bound"

  Rule: Refused destinations are reported

    Scenario: The finished event lists them
      Given a cidx.toml containing:
        """
        [build]
        containers = ["curious"]

        [containers.curious]
        image = "scenario/image:fixture"
        command = "true"
        """
      And the launcher asks for the "public" network
      And the container "curious" is refused "192.168.1.1:22/tcp,10.0.0.1:53/udp"
      When the target "build" of that configuration is run
      Then the finished event of "curious" should list the refused destinations "192.168.1.1:22/tcp,10.0.0.1:53/udp"

  Rule: The network is part of what a container is reused for

    Scenario: Bounding the network recreates the container
      Given a tool "cargo-build" that runs as the host user
      When the tool is bounded to the public network
      Then the container created before must not be reused

    Scenario: Without the option the container is still reused
      Given a tool "cargo-build" that runs as the host user
      When the same tool is run again
      Then the container created before is reused

  Rule: Podman is refused rather than half bounded

    Scenario: Podman cannot give the guarantee
      Given the launcher asks for the "public" network
      Then Podman should refuse to run a container, saying "not supported with Podman"
