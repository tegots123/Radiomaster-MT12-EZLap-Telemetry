package main

// Decoder on a COM port (Robitronic protocol, 38400 baud).
// Used when ezlap.ini sets decoder_port, e.g. for decoders that show up
// in Device Manager under "Ports (COM & LPT)" instead of as a USB HID device.

type serialDecoder struct {
	p  SerialPort
	ch chan []byte
}

func OpenSerialDecoder(port string) (Decoder, error) {
	p, err := OpenSerial(port, 38400)
	if err != nil {
		return nil, err
	}
	d := &serialDecoder{p: p, ch: make(chan []byte, 64)}
	go d.reader()
	return d, nil
}

func (d *serialDecoder) reader() {
	defer close(d.ch)
	buf := make([]byte, 256)
	for {
		n, err := d.p.Read(buf) // returns after ~100 ms with n=0 when idle
		if err != nil {
			return
		}
		if n > 0 {
			d.ch <- append([]byte(nil), buf[:n]...)
		}
	}
}

func (d *serialDecoder) Data() <-chan []byte { return d.ch }

func (d *serialDecoder) Start() error {
	_, err := d.p.Write(robitronicInit)
	return err
}

func (d *serialDecoder) Close() { d.p.Close() }
