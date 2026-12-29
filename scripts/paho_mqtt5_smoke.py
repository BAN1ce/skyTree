#!/usr/bin/env python3
import os
import queue
import random
import sys
import threading

import paho.mqtt.client as mqtt


HOST = os.environ.get("SKYTREE_MQTT_HOST", "127.0.0.1")
PORT = int(os.environ.get("SKYTREE_MQTT_PORT", "1883"))
TOPIC_PREFIX = os.environ.get("SKYTREE_MQTT5_INTEROP_TOPIC_PREFIX", "skytree/interop")
CLIENT_PREFIX = os.environ.get("SKYTREE_MQTT5_INTEROP_CLIENT_PREFIX", "skytree-interop")


def new_client(suffix):
    client_id = f"{CLIENT_PREFIX}-paho-{suffix}-{random.randint(1000, 999999)}"
    try:
        return mqtt.Client(
            callback_api_version=mqtt.CallbackAPIVersion.VERSION2,
            client_id=client_id,
            protocol=mqtt.MQTTv5,
        )
    except AttributeError:
        return mqtt.Client(client_id=client_id, protocol=mqtt.MQTTv5)


def main():
    topic = f"{TOPIC_PREFIX}/paho/{random.randint(1000, 999999)}"
    payload = f"mqtt5-interop-paho-{random.randint(1000, 999999)}".encode()
    received = queue.Queue()

    sub = new_client("sub")
    pub = new_client("pub")

    def on_message(_client, _userdata, msg):
        received.put(msg.payload)

    ready = threading.Event()
    subscribed = threading.Event()
    publisher_ready = threading.Event()

    def connected(client, userdata, flags, reason, properties=None):
        if reason == 0:
            (ready if client is sub else publisher_ready).set()

    def on_subscribe(client, userdata, mid, codes, properties=None):
        if len(codes) == 1 and codes[0] == 1:
            subscribed.set()

    sub.on_connect = pub.on_connect = connected
    sub.on_message = on_message
    sub.on_subscribe = on_subscribe
    try:
        sub.connect(HOST, PORT, keepalive=30)
        sub.loop_start()
        if not ready.wait(10):
            raise RuntimeError("subscriber CONNACK missing or rejected")
        sub.subscribe(topic, qos=1)
        if not subscribed.wait(10):
            raise RuntimeError("QoS 1 SUBACK missing or rejected")
        pub.connect(HOST, PORT, keepalive=30)
        pub.loop_start()
        if not publisher_ready.wait(10):
            raise RuntimeError("publisher CONNACK missing or rejected")
        info = pub.publish(topic, payload, qos=1)
        info.wait_for_publish(timeout=10)
        if not info.is_published():
            raise RuntimeError("PUBACK timeout")
        try:
            got = received.get(timeout=10)
        except queue.Empty:
            got = None
    finally:
        for client in (pub, sub):
            client.disconnect()
            client.loop_stop()

    if got != payload:
        print(f"paho MQTT5 smoke payload mismatch: got={got!r} want={payload!r}", file=sys.stderr)
        return 1
    print("paho MQTT5 smoke passed.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
