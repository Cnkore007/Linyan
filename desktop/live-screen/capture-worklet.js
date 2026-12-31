// Each packet contains 40 ms of microphone audio followed by its playback reference.
class DuplexCapture extends AudioWorkletProcessor {
  constructor() {
    super();
    this.frameLength = 640;
    this.packet = new Float32Array(this.frameLength * 2);
    this.used = 0;
    this.peak = 0;
  }

  process(inputs) {
    const microphone = inputs[0]?.[0];
    const playback = inputs[1]?.[0];
    if (!microphone) return true;

    for (let index = 0; index < microphone.length; index++) {
      const voice = microphone[index];
      const reference = playback?.[index] ?? 0;
      this.packet[this.used] = voice;
      this.packet[this.frameLength + this.used] = reference;
      this.peak = Math.max(this.peak, 3 * Math.abs(voice), Math.abs(reference));
      if (++this.used === this.frameLength) {
        const samples = this.packet.buffer;
        this.port.postMessage({ samples, peak: this.peak, end: (currentFrame + index + 1) / sampleRate }, [samples]);
        this.packet = new Float32Array(this.frameLength * 2);
        this.used = 0;
        this.peak = 0;
      }
    }
    return true;
  }
}

registerProcessor('duplex-capture', DuplexCapture);
